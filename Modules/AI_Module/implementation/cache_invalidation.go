package implementation

import (
	"errors"
	"fmt"
)

// ConfigurationCacheInvalidator is implemented by providers that retain
// configuration-scoped clients.
type ConfigurationCacheInvalidator interface {
	InvalidateConfiguration(configurationRef string) error
}

// InvalidateConfiguration retires cached clients for the configuration across
// registered implementations. Implementations without a cache need not
// implement ConfigurationCacheInvalidator.
func (r *Resolver) InvalidateConfiguration(configurationRef string) error {
	if r == nil {
		return fmt.Errorf("AI implementation resolver must not be nil")
	}
	if configurationRef == "" {
		return fmt.Errorf("configuration reference must not be empty")
	}

	r.mu.RLock()
	implementations := make([]AIImplementation, 0, len(r.implementations))
	for _, implementation := range r.implementations {
		implementations = append(implementations, implementation)
	}
	r.mu.RUnlock()

	var result error
	for _, implementation := range implementations {
		invalidator, ok := implementation.(ConfigurationCacheInvalidator)
		if !ok {
			continue
		}
		if err := invalidator.InvalidateConfiguration(configurationRef); err != nil {
			result = errors.Join(result, err)
		}
	}
	return result
}
