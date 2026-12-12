package implementation

import (
	"context"
	"errors"
	"pride-ai-module/contracts/execution"
	"testing"
)

type cacheInvalidationTestImplementation struct {
	calls int
	ref   string
	err   error
}

func (i *cacheInvalidationTestImplementation) Execute(_ context.Context, _ execution.AIExecutionRequest, _ execution.AIExecutionContext) (execution.AIExecutionResult, error) {
	return execution.AIExecutionResult{}, nil
}

func (i *cacheInvalidationTestImplementation) InvalidateConfiguration(ref string) error {
	i.calls++
	i.ref = ref
	return i.err
}

func TestResolverInvalidatesEveryRegisteredCache(t *testing.T) {
	resolver := NewResolver()
	first := &cacheInvalidationTestImplementation{}
	second := &cacheInvalidationTestImplementation{}
	if err := resolver.Register("first", first); err != nil { t.Fatal(err) }
	if err := resolver.Register("second", second); err != nil { t.Fatal(err) }

	if err := resolver.InvalidateConfiguration("config-one"); err != nil {
		t.Fatalf("InvalidateConfiguration: %v", err)
	}
	for name, implementation := range map[string]*cacheInvalidationTestImplementation{"first": first, "second": second} {
		if implementation.calls != 1 || implementation.ref != "config-one" {
			t.Fatalf("%s invalidation = (%d, %q), want (1, config-one)", name, implementation.calls, implementation.ref)
		}
	}
}

func TestResolverAggregatesCacheInvalidationFailures(t *testing.T) {
	resolver := NewResolver()
	firstErr := errors.New("first close failed")
	secondErr := errors.New("second close failed")
	first := &cacheInvalidationTestImplementation{err: firstErr}
	second := &cacheInvalidationTestImplementation{err: secondErr}
	if err := resolver.Register("first", first); err != nil { t.Fatal(err) }
	if err := resolver.Register("second", second); err != nil { t.Fatal(err) }

	err := resolver.InvalidateConfiguration("config-one")
	if !errors.Is(err, firstErr) || !errors.Is(err, secondErr) {
		t.Fatalf("invalidation error = %v, want both provider errors", err)
	}
	if first.calls != 1 || second.calls != 1 {
		t.Fatalf("all invalidators must be attempted: first=%d second=%d", first.calls, second.calls)
	}
}

func TestResolverRejectsEmptyConfigurationReference(t *testing.T) {
	resolver := NewResolver()
	if err := resolver.InvalidateConfiguration(""); err == nil {
		t.Fatal("empty configuration reference must be rejected")
	}
}
