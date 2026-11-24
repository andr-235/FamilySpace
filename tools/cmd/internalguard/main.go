// Command internalguard доказывает, что gateway не пропускает внутренние
// маршруты до upstream.
//
// Проверка использует управляемые upstream-счётчики и собранный production-образ
// gateway: если запрос дошёл до upstream, счётчик увеличивается. Поэтому «404 от
// gateway» подтверждается отсутствием вызова, а не только кодом ответа.
//
// Запуск из корня репозитория после `docker compose build gateway`:
//
//	go run ./tools/cmd/internalguard
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultImage       = "familyspace-gateway:local"
	defaultToolsDir    = "tools"
	defaultGatewayPort = 18080
	defaultCorePort    = 18091
	defaultChatPort    = 18092
	// upstreamImage — образ с компилятором для служебного upstream. Версия
	// совпадает с tools/Dockerfile и compose.yaml.
	upstreamImage = "golang:1.26.11-trixie"
	// maxBodySize ограничивает ответы, которые читает проверка.
	maxBodySize = 1 << 20
)

// internalPaths — варианты записи внутреннего маршрута, которые gateway обязан
// скрыть. Набор покрывает точные пути, повторные слеши, dot-segments,
// percent-encoding и регистр.
var internalPaths = []string{
	"/_internal",
	"/_internal/",
	"/_internal/v1/sessions/validate",
	"/api/_internal",
	"/api/_internal/",
	"/api/_internal/v1/sessions/validate",
	"/chat/_internal",
	"/chat/_internal/v1/sessions/validate",
	"//_internal/v1/sessions/validate",
	"/api//_internal/v1/sessions/validate",
	"/./_internal/v1/sessions/validate",
	"/api/./_internal/v1/sessions/validate",
	"/x/../_internal/v1/sessions/validate",
	"/api/x/../_internal/v1/sessions/validate",
	"/%5Finternal/v1/sessions/validate",
	"/%5finternal/v1/sessions/validate",
	"/api/%5Finternal/v1/sessions/validate",
	"/_%69nternal/v1/sessions/validate",
	"/_internal%2fv1/sessions/validate",
	"/%255Finternal/v1/sessions/validate",
	"/%255finternal/v1/sessions/validate",
	"/api/%255Finternal/v1/sessions/validate",
	"/chat/%255Finternal/v1/sessions/validate",
	"/API/_INTERNAL/v1/sessions/validate",
}

// guardMethods — блокировка не должна зависеть от метода запроса.
var guardMethods = []string{
	http.MethodGet,
	http.MethodPost,
	http.MethodHead,
	http.MethodOptions,
}

// options — параметры прогона.
type options struct {
	image       string
	toolsDir    string
	gatewayPort int
	corePort    int
	chatPort    int
	keep        bool
	timeout     time.Duration
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("internalguard", flag.ContinueOnError)
	flags.SetOutput(stderr)

	opts := options{}
	flags.StringVar(&opts.image, "image", defaultImage, "production-образ gateway")
	flags.StringVar(&opts.toolsDir, "tools-dir", defaultToolsDir, "каталог модуля tools с countingupstream")
	flags.IntVar(&opts.gatewayPort, "gateway-port", defaultGatewayPort, "loopback-порт gateway")
	flags.IntVar(&opts.corePort, "core-port", defaultCorePort, "loopback-порт счётчика Core")
	flags.IntVar(&opts.chatPort, "chat-port", defaultChatPort, "loopback-порт счётчика Chat")
	flags.BoolVar(&opts.keep, "keep", false, "оставить контейнеры для разбора")
	flags.DurationVar(&opts.timeout, "timeout", 5*time.Second, "таймаут одного HTTP-запроса")

	if err := flags.Parse(args); err != nil {
		return 2
	}
	for name, port := range map[string]int{
		"gateway-port": opts.gatewayPort,
		"core-port":    opts.corePort,
		"chat-port":    opts.chatPort,
	} {
		if port <= 0 || port > 65535 {
			fmt.Fprintf(stderr, "internalguard: -%s должен быть в диапазоне 1..65535\n", name)
			return 2
		}
	}
	if opts.timeout <= 0 {
		fmt.Fprintln(stderr, "internalguard: таймаут должен быть положительным")
		return 2
	}

	toolsDir, err := resolveToolsDir(opts.toolsDir)
	if err != nil {
		fmt.Fprintf(stderr, "internalguard: %v\n", err)
		return 2
	}

	probe := &probe{
		client: &http.Client{
			Timeout: opts.timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		out: stdout,
	}

	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	network := "fs-guard-net-" + suffix
	coreContainer := "fs-guard-core-" + suffix
	chatContainer := "fs-guard-chat-" + suffix
	gatewayContainer := "fs-guard-gateway-" + suffix

	if err := probe.requireDocker(stderr); err != nil {
		fmt.Fprintf(stderr, "internalguard: %v\n", err)
		return 1
	}
	if err := probe.requireImage(opts.image); err != nil {
		fmt.Fprintf(stderr, "internalguard: %v\n", err)
		return 1
	}
	if err := runCommand(stderr, "docker", "network", "create", network); err != nil {
		fmt.Fprintf(stderr, "internalguard: сеть не создана: %v\n", err)
		return 1
	}

	cleanup := func() {
		if opts.keep {
			fmt.Fprintf(stdout, "Контейнеры оставлены: %s, %s, %s (сеть %s)\n",
				coreContainer, chatContainer, gatewayContainer, network)
			return
		}
		for _, name := range []string{gatewayContainer, coreContainer, chatContainer} {
			_ = exec.Command("docker", "rm", "-f", name).Run()
		}
		_ = exec.Command("docker", "network", "rm", network).Run()
	}
	defer cleanup()

	if err := startUpstream(stderr, coreContainer, network, "core-api", toolsDir, opts.corePort); err != nil {
		fmt.Fprintf(stderr, "internalguard: upstream Core не запущен: %v\n", err)
		return 1
	}
	if err := startUpstream(stderr, chatContainer, network, "chat", toolsDir, opts.chatPort); err != nil {
		fmt.Fprintf(stderr, "internalguard: upstream Chat не запущен: %v\n", err)
		return 1
	}
	if err := runCommand(stderr, "docker", "run", "-d", "--rm",
		"--name", gatewayContainer,
		"--network", network,
		"-p", fmt.Sprintf("127.0.0.1:%d:80", opts.gatewayPort),
		opts.image,
	); err != nil {
		fmt.Fprintf(stderr, "internalguard: gateway не запущен: %v\n", err)
		return 1
	}

	gatewayURL := fmt.Sprintf("http://127.0.0.1:%d", opts.gatewayPort)
	coreStatsURL := fmt.Sprintf("http://127.0.0.1:%d/__stats", opts.corePort)
	chatStatsURL := fmt.Sprintf("http://127.0.0.1:%d/__stats", opts.chatPort)
	coreResetURL := fmt.Sprintf("http://127.0.0.1:%d/__reset", opts.corePort)
	chatResetURL := fmt.Sprintf("http://127.0.0.1:%d/__reset", opts.chatPort)

	if err := probe.waitReady(gatewayURL, coreStatsURL, chatStatsURL, 90*time.Second); err != nil {
		fmt.Fprintf(stderr, "internalguard: стенд не готов: %v\n", err)
		return 1
	}

	failed := 0
	report := func(ok bool, format string, values ...any) {
		if ok {
			fmt.Fprintf(stdout, "PASS  "+format+"\n", values...)
			return
		}
		failed++
		fmt.Fprintf(stdout, "FAIL  "+format+"\n", values...)
	}

	for _, resetURL := range []string{coreResetURL, chatResetURL} {
		if err := probe.call(http.MethodPost, resetURL, ""); err != nil {
			fmt.Fprintf(stderr, "internalguard: счётчики не сброшены: %v\n", err)
			return 1
		}
	}

	// Матрица внутренних путей: каждый запрос обязан получить 404 от gateway.
	attempts := 0
	for _, method := range guardMethods {
		for _, path := range internalPaths {
			attempts++
			status, contentType, body, err := probe.request(method, gatewayURL+path)
			switch {
			case err != nil:
				report(false, "%s %s — запрос не выполнен: %v", method, path, err)
			case status != http.StatusNotFound:
				report(false, "%s %s — статус %d, ожидался 404", method, path, status)
			case !isJSON(contentType):
				report(false, "%s %s — Content-Type %q, ожидался JSON", method, path, contentType)
			case method != http.MethodHead && envelopeCode(body) != "not_found":
				report(false, "%s %s — code %q, ожидался not_found", method, path, envelopeCode(body))
			}
		}
	}
	coreAfterGuard, err := probe.stats(coreStatsURL)
	if err != nil {
		fmt.Fprintf(stderr, "internalguard: счётчик Core недоступен: %v\n", err)
		return 1
	}
	chatAfterGuard, err := probe.stats(chatStatsURL)
	if err != nil {
		fmt.Fprintf(stderr, "internalguard: счётчик Chat недоступен: %v\n", err)
		return 1
	}
	report(failed == 0, "все %d попыток обхода gateway скрыты (4 метода × %d путей)",
		attempts, len(internalPaths))
	report(coreAfterGuard.Total == 0 && chatAfterGuard.Total == 0,
		"upstream не получил ни одного скрытого запроса (Core: %d, Chat: %d)",
		coreAfterGuard.Total, chatAfterGuard.Total)

	// Контрольные запросы доказывают, что стенд действительно проксирует: иначе
	// нулевой счётчик означал бы сломанную конфигурацию, а не работающий guard.
	for _, resetURL := range []string{coreResetURL, chatResetURL} {
		if err := probe.call(http.MethodPost, resetURL, ""); err != nil {
			fmt.Fprintf(stderr, "internalguard: счётчики не сброшены: %v\n", err)
			return 1
		}
	}

	status, _, _, err := probe.request(http.MethodGet, gatewayURL+"/api/v1/info")
	report(err == nil && status == http.StatusOK,
		"контроль: GET /api/v1/info проксируется (статус %d)", status)

	status, _, _, err = probe.request(http.MethodGet, gatewayURL+"/chat/v1/status")
	report(err == nil && status == http.StatusOK,
		"контроль: GET /chat/v1/status проксируется (статус %d)", status)

	status, contentType, _, err := probe.request(http.MethodGet, gatewayURL+"/")
	report(err == nil && status == http.StatusOK && strings.Contains(contentType, "text/html"),
		"контроль: статика PWA отдаётся самим gateway (статус %d)", status)

	status, _, _, err = probe.request(http.MethodGet, gatewayURL+"/api/v1/_internalx")
	report(err == nil && status == http.StatusOK,
		"точность: /api/v1/_internalx не блокируется, а проксируется (статус %d)", status)

	status, _, _, err = probe.request(http.MethodGet, gatewayURL+"/chat/v1/_internalx")
	report(err == nil && status == http.StatusOK,
		"точность: /chat/v1/_internalx не блокируется, а проксируется (статус %d)", status)

	coreAfterControls, err := probe.stats(coreStatsURL)
	if err != nil {
		fmt.Fprintf(stderr, "internalguard: счётчик Core недоступен: %v\n", err)
		return 1
	}
	chatAfterControls, err := probe.stats(chatStatsURL)
	if err != nil {
		fmt.Fprintf(stderr, "internalguard: счётчик Chat недоступен: %v\n", err)
		return 1
	}
	report(coreAfterControls.Total == 2 && chatAfterControls.Total == 2,
		"счётчики после контроля: Core %d (ожидалось 2), Chat %d (ожидалось 2)",
		coreAfterControls.Total, chatAfterControls.Total)

	if failed > 0 {
		fmt.Fprintf(stdout, "ИТОГ: FAIL (провалено %d проверок)\n", failed)
		return 1
	}
	fmt.Fprintln(stdout, "ИТОГ: PASS")
	return 0
}

// resolveToolsDir находит модуль tools: явный флаг, текущий каталог или
// подкаталог tools корня репозитория. Так команда запускается и из корня, и из
// каталога модуля.
func resolveToolsDir(value string) (string, error) {
	candidates := []string{value}
	if workingDir, err := os.Getwd(); err == nil {
		candidates = append(candidates, workingDir, filepath.Join(workingDir, "tools"))
	}
	for _, candidate := range candidates {
		absolute, err := filepath.Abs(candidate)
		if err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(absolute, "cmd", "countingupstream")); err == nil {
			return absolute, nil
		}
	}
	return "", fmt.Errorf("не найден модуль tools с cmd/countingupstream (проверен %q)", value)
}

// startUpstream запускает countingupstream с сетевым псевдонимом сервиса.
func startUpstream(stderr io.Writer, name, network, alias, toolsDir string, port int) error {
	return runCommand(stderr, "docker", "run", "-d", "--rm",
		"--name", name,
		"--network", network,
		"--network-alias", alias,
		"-p", fmt.Sprintf("127.0.0.1:%d:8080", port),
		"-e", "UPSTREAM_NAME="+alias,
		"-e", "GOFLAGS=-mod=readonly",
		"-v", dockerVolumePath(toolsDir)+":/src:ro",
		"-w", "/src",
		upstreamImage,
		"go", "run", "./cmd/countingupstream",
	)
}

// dockerVolumePath приводит Windows-путь к виду, который принимает Docker CLI:
// буква диска и обратные слеши ломают разбор аргумента -v. Замена выполняется
// и на не-Windows хосте, чтобы поведение не зависело от платформы проверки.
func dockerVolumePath(path string) string {
	slashed := strings.ReplaceAll(filepath.ToSlash(path), `\`, "/")
	return slashed
}

// runCommand выполняет команду и возвращает ошибку с хвостом вывода, чтобы
// сбой docker был диагностируемым, а не безмолвным.
func runCommand(stderr io.Writer, name string, args ...string) error {
	command := exec.Command(name, args...)
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	if err := command.Run(); err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(output.String()))
	}
	return nil
}

// stats — ответ служебного счётчика upstream.
type stats struct {
	Name  string `json:"name"`
	Total int    `json:"total"`
}

// probe выполняет HTTP-запросы проверки.
type probe struct {
	client *http.Client
	out    io.Writer
}

func (p *probe) requireDocker(stderr io.Writer) error {
	if _, err := exec.LookPath("docker"); err != nil {
		return errors.New("docker не найден в PATH")
	}
	if err := runCommand(stderr, "docker", "version", "--format", "{{.Server.Version}}"); err != nil {
		return fmt.Errorf("Docker daemon недоступен: %w", err)
	}
	return nil
}

func (p *probe) requireImage(image string) error {
	if err := runCommand(io.Discard, "docker", "image", "inspect", image, "--format", "{{.Id}}"); err != nil {
		return fmt.Errorf("образ %s не найден: выполните docker compose build gateway", image)
	}
	return nil
}

// waitReady ждёт готовности gateway и обоих счётчиков.
func (p *probe) waitReady(gatewayURL, coreStatsURL, chatStatsURL string, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	var lastErr error
	for time.Now().Before(deadline) {
		status, contentType, _, err := p.request(http.MethodGet, gatewayURL+"/")
		if err == nil && status == http.StatusOK && strings.Contains(contentType, "text/html") {
			_, coreErr := p.stats(coreStatsURL)
			_, chatErr := p.stats(chatStatsURL)
			if coreErr == nil && chatErr == nil {
				return nil
			}
			lastErr = errors.Join(coreErr, chatErr)
		} else {
			lastErr = err
			if err == nil {
				lastErr = fmt.Errorf("gateway ответил %d (%s)", status, contentType)
			}
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("за %s стенд не поднялся: %v", limit, lastErr)
}

func (p *probe) stats(url string) (stats, error) {
	status, _, body, err := p.request(http.MethodGet, url)
	if err != nil {
		return stats{}, err
	}
	if status != http.StatusOK {
		return stats{}, fmt.Errorf("счётчик ответил %d", status)
	}
	var snapshot stats
	if err := json.Unmarshal(body, &snapshot); err != nil {
		return stats{}, fmt.Errorf("счётчик вернул некорректный JSON: %w", err)
	}
	return snapshot, nil
}

func (p *probe) call(method, url, body string) error {
	status, _, _, err := p.request(method, url)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("%s %s вернул %d", method, url, status)
	}
	return nil
}

// request выполняет запрос и возвращает статус, Content-Type, тело и код ошибки
// конверта. Тело читается с ограничением.
func (p *probe) request(method, url string) (int, string, []byte, error) {
	var reader io.Reader
	if method == http.MethodPost {
		reader = strings.NewReader("")
	}
	request, err := http.NewRequest(method, url, reader)
	if err != nil {
		return 0, "", nil, err
	}
	response, err := p.client.Do(request)
	if err != nil {
		return 0, "", nil, err
	}
	defer response.Body.Close()

	contentType := response.Header.Get("Content-Type")
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBodySize+1))
	if err != nil {
		return response.StatusCode, contentType, nil, err
	}
	return response.StatusCode, contentType, body, nil
}

// envelopeCode читает машинный код ошибки из JSON-конверта. Пустая строка
// означает, что тело не является конвертом.
func envelopeCode(body []byte) string {
	var envelope struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return ""
	}
	return envelope.Code
}

// isJSON проверяет тип ответа без учёта параметров.
func isJSON(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}
