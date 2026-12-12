package configuration

import (
	"context"
	"errors"
	"fmt"
)

// Delete removes a configuration only after every registered provider cache
// has retired clients associated with it. Invalidation intentionally happens
// before persistence deletion: if invalidation fails, the configuration stays
// available; if deletion subsequently fails, rebuilding an evicted client is
// safe.
func (s *ConfigurationService) Delete(
	ctx context.Context,
	configurationRef string,
	invalidator ConfigurationInvalidator,
) error {
	if s == nil {
		return errors.New("configuration service must not be nil")
	}
	if s.store == nil {
		return errors.New("configuration store must not be nil")
	}
	if ctx == nil {
		return errors.New("configuration delete context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if configurationRef == "" {
		return ErrConfigurationRefNotFound
	}
	if invalidator == nil {
		return errors.New("configuration cache invalidator must not be nil")
	}

	if _, err := s.store.GetByRef(ctx, configurationRef); err != nil {
		return fmt.Errorf("get configuration before deletion: %w", err)
	}

	if err := invalidator.InvalidateConfiguration(configurationRef); err != nil {
		return fmt.Errorf("invalidate provider clients before configuration deletion: %w", err)
	}

	if err := s.store.Delete(ctx, configurationRef); err != nil {
		return fmt.Errorf("delete AI configuration: %w", err)
	}
	return nil
}
