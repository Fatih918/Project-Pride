package configuration

import "context"

type Store interface {
	GetActive(
		ctx context.Context,
	) (AIConfiguration, error)
}

type ConfigurationStore interface {
	Create(
		ctx context.Context,
		configuration AIConfiguration,
	) error

	GetByRef(
		ctx context.Context,
		configurationRef string,
	) (AIConfiguration, error)

	Delete(
		ctx context.Context,
		configurationRef string,
	) error

	Select(
		ctx context.Context,
		configurationRef string,
	) error

	ReplaceCredentialRef(
		ctx context.Context,
		configurationRef string,
		expectedCredentialRef string,
		newCredentialRef string,
	) error
}

// ConfigurationLister provides bounded, stable keyset pagination without
// changing the write-oriented ConfigurationStore contract.
type ConfigurationLister interface {
	ListPage(
		ctx context.Context,
		afterRef string,
		limit int,
	) ([]AIConfiguration, error)
}
