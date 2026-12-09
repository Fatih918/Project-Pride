package selection

import (
	"context"
	"errors"
	"fmt"

	"pride-ai-module/configuration"
	selectioncontract "pride-ai-module/contracts/selection"
)

// ConfigurationStoreAdapter persists the selected configuration through the
// configuration store's existing active-configuration state. This avoids
// maintaining a second, independently mutable selection record.
type ConfigurationStoreAdapter struct {
	store interface {
		GetActive(context.Context) (configuration.AIConfiguration, error)
		Select(context.Context, string) error
	}
}

func NewConfigurationStoreAdapter(store interface {
	GetActive(context.Context) (configuration.AIConfiguration, error)
	Select(context.Context, string) error
}) *ConfigurationStoreAdapter {
	return &ConfigurationStoreAdapter{store: store}
}

func (a *ConfigurationStoreAdapter) Get(
	ctx context.Context,
) (selectioncontract.ConfigurationSelection, error) {
	if ctx == nil {
		return selectioncontract.ConfigurationSelection{}, errors.New("context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return selectioncontract.ConfigurationSelection{}, err
	}
	if a == nil || a.store == nil {
		return selectioncontract.ConfigurationSelection{}, errors.New("configuration store adapter must not be nil")
	}

	active, err := a.store.GetActive(ctx)
	if err != nil {
		return selectioncontract.ConfigurationSelection{}, fmt.Errorf("get active AI configuration: %w", err)
	}
	if active.Ref == "" {
		return selectioncontract.ConfigurationSelection{}, ErrConfigurationNotSelected
	}

	return selectioncontract.ConfigurationSelection{ConfigurationRef: active.Ref}, nil
}

func (a *ConfigurationStoreAdapter) Set(
	ctx context.Context,
	selected selectioncontract.ConfigurationSelection,
) error {
	if ctx == nil {
		return errors.New("context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if a == nil || a.store == nil {
		return errors.New("configuration store adapter must not be nil")
	}
	if selected.ConfigurationRef == "" {
		return ErrConfigurationRefEmpty
	}

	if err := a.store.Select(ctx, selected.ConfigurationRef); err != nil {
		return fmt.Errorf("persist selected AI configuration: %w", err)
	}
	return nil
}

var _ selectioncontract.SelectionStore = (*ConfigurationStoreAdapter)(nil)
