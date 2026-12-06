//go:build integration

package spacedeletion

import (
	"context"

	"github.com/andr-235/familyspace/core/internal/pgadvisory"
)

// SetAcquireGuardForIntegration подменяет границу захвата advisory-блокировок
// в интеграционном тесте. Файл собирается только с тегом integration:
// production-сборка и публичный API пакета не меняются. Передача nil
// возвращает штатный pgadvisory.Acquire.
func SetAcquireGuardForIntegration(
	service *Service,
	acquire func(context.Context) (pgadvisory.AcquireResult, func() pgadvisory.ReleaseReport),
) {
	if service == nil {
		return
	}
	if acquire == nil {
		service.acquireGuard = nil
		return
	}
	service.acquireGuard = func(ctx context.Context) (pgadvisory.AcquireResult, lockRelease) {
		result, release := acquire(ctx)
		if release == nil {
			return result, nil
		}
		return result, lockRelease(release)
	}
}
