// Command storage-init обеспечивает существование приватного бакета медиа.
//
// Команда работает через стандартный S3 API (HeadBucket/CreateBucket), не
// использует CLI конкретного поставщика и идемпотентна: повторный запуск не
// меняет содержимое существующего бакета.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const requestTimeout = 30 * time.Second

// config содержит параметры хранилища, полученные только из окружения.
type config struct {
	Endpoint  string
	Region    string
	AccessKey string
	SecretKey string
	Bucket    string
}

// validate называет все отсутствующие переменные и не раскрывает их значения.
func (c config) validate() error {
	missing := make([]string, 0, 5)
	for _, field := range []struct {
		name  string
		value string
	}{
		{"S3_ENDPOINT", c.Endpoint},
		{"S3_REGION", c.Region},
		{"S3_ACCESS_KEY", c.AccessKey},
		{"S3_SECRET_KEY", c.SecretKey},
		{"S3_BUCKET", c.Bucket},
	} {
		if strings.TrimSpace(field.value) == "" {
			missing = append(missing, field.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("не заданы обязательные переменные окружения: %s", strings.Join(missing, ", "))
	}
	return nil
}

func loadConfig(getenv func(string) string) config {
	return config{
		Endpoint:  strings.TrimSpace(getenv("S3_ENDPOINT")),
		Region:    strings.TrimSpace(getenv("S3_REGION")),
		AccessKey: getenv("S3_ACCESS_KEY"),
		SecretKey: getenv("S3_SECRET_KEY"),
		Bucket:    strings.TrimSpace(getenv("S3_BUCKET")),
	}
}

func main() {
	checkOnly := flag.Bool("check", false, "только проверить доступность бакета, не создавая его")
	checkAnonymous := flag.Bool("check-anonymous", false, "проверить, что анонимный доступ к бакету запрещён")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	cfg := loadConfig(os.Getenv)
	if err := cfg.validate(); err != nil {
		logger.Error("конфигурация некорректна", "error", err.Error())
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	if err := run(ctx, logger, cfg, *checkOnly, *checkAnonymous); err != nil {
		logger.Error("инициализация хранилища не выполнена", "error", err.Error())
		os.Exit(1)
	}
}

// run приводит хранилище к целевому состоянию и проверяет приватность бакета.
func run(ctx context.Context, logger *slog.Logger, cfg config, checkOnly, checkAnonymous bool) error {
	ensure := !checkOnly && !checkAnonymous
	verifyAnonymous := checkAnonymous || ensure

	logger.Info("проверка хранилища", "endpoint", cfg.Endpoint, "region", cfg.Region, "bucket", cfg.Bucket)

	client := newClient(cfg, false)
	exists, err := bucketExists(ctx, client, cfg.Bucket)
	if err != nil {
		return fmt.Errorf("проверка бакета %q: %w", cfg.Bucket, err)
	}

	switch {
	case exists:
		logger.Info("бакет уже существует", "bucket", cfg.Bucket)
	case checkOnly || checkAnonymous:
		return fmt.Errorf("бакет %q не найден", cfg.Bucket)
	default:
		if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(cfg.Bucket)}); err != nil {
			return fmt.Errorf("создание бакета %q: %w", cfg.Bucket, err)
		}
		logger.Info("бакет создан", "bucket", cfg.Bucket)
	}

	if verifyAnonymous {
		if err := checkAnonymousDenied(ctx, cfg); err != nil {
			return err
		}
		logger.Info("анонимный доступ запрещён", "bucket", cfg.Bucket)
	}

	if checkOnly {
		logger.Info("бакет доступен", "bucket", cfg.Bucket)
	}
	return nil
}

// bucketExists различает отсутствующий бакет (404) и ошибку доступа.
func bucketExists(ctx context.Context, client *s3.Client, bucket string) (bool, error) {
	_, err := client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(bucket)})
	if err == nil {
		return true, nil
	}
	var responseErr *awshttp.ResponseError
	if errors.As(err, &responseErr) && responseErr.HTTPStatusCode() == http.StatusNotFound {
		return false, nil
	}
	return false, err
}

// checkAnonymousDenied требует, чтобы неподписанный запрос списка объектов был
// отклонён самим хранилищем, а не клиентом.
func checkAnonymousDenied(ctx context.Context, cfg config) error {
	client := newClient(cfg, true)
	_, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(cfg.Bucket)})
	if err == nil {
		return fmt.Errorf("хранилище разрешает анонимный доступ к бакету %q", cfg.Bucket)
	}
	var responseErr *awshttp.ResponseError
	if errors.As(err, &responseErr) {
		switch responseErr.HTTPStatusCode() {
		case http.StatusUnauthorized, http.StatusForbidden:
			return nil
		default:
			return fmt.Errorf("анонимный запрос отклонён с кодом %d вместо 401/403: %w", responseErr.HTTPStatusCode(), err)
		}
	}
	return fmt.Errorf("анонимная проверка не дала HTTP-ответа: %w", err)
}

// newClient создаёт S3-клиент с адресацией по пути и настройками контрольных
// сумм, совместимыми с не-AWS S3-серверами.
func newClient(cfg config, anonymous bool) *s3.Client {
	awsConfig := aws.Config{Region: cfg.Region}
	if anonymous {
		awsConfig.Credentials = aws.AnonymousCredentials{}
	} else {
		awsConfig.Credentials = credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, "")
	}
	return s3.NewFromConfig(awsConfig, func(options *s3.Options) {
		options.BaseEndpoint = aws.String(cfg.Endpoint)
		options.UsePathStyle = true
		options.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		options.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
}
