// Package server запускает HTTP-сервер и завершает его по отмене контекста:
// приём соединений прекращается, активные запросы получают ответ.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

const readHeaderTimeout = 5 * time.Second

// Server — HTTP-сервер с таймаутом корректного завершения.
type Server struct {
	httpServer      *http.Server
	logger          *slog.Logger
	shutdownTimeout time.Duration
}

// New создаёт сервер, который слушает addr и пишет журнал через logger.
func New(addr string, handler http.Handler, logger *slog.Logger, shutdownTimeout time.Duration) *Server {
	return &Server{
		httpServer: &http.Server{
			Addr:              addr,
			Handler:           handler,
			ReadHeaderTimeout: readHeaderTimeout,
			ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
		},
		logger:          logger,
		shutdownTimeout: shutdownTimeout,
	}
}

// Run принимает соединения до отмены ctx, затем завершает активные запросы в
// пределах shutdownTimeout. Отмена ctx не является ошибкой.
func (s *Server) Run(ctx context.Context) error {
	listener, err := net.Listen("tcp", s.httpServer.Addr)
	if err != nil {
		return fmt.Errorf("запуск HTTP-сервера на %s: %w", s.httpServer.Addr, err)
	}
	s.logger.Info("HTTP-сервер запущен", "addr", listener.Addr().String())

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- s.httpServer.Serve(listener)
	}()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("работа HTTP-сервера: %w", err)
	case <-ctx.Done():
	}

	s.logger.Info("получен сигнал остановки", "shutdown_timeout", s.shutdownTimeout.String())

	shutdownCtx, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
	defer cancel()
	if err := s.httpServer.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("корректное завершение HTTP-сервера: %w", err)
	}
	if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("работа HTTP-сервера: %w", err)
	}

	s.logger.Info("HTTP-сервер остановлен")
	return nil
}
