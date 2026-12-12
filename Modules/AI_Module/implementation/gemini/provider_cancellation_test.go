package gemini

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/genai"
)

// blockingContentGenerator models the context-aware boundary exposed by the
// GenAI SDK. It does not make a network request.
type blockingContentGenerator struct {
	started chan struct{}
}

func (g *blockingContentGenerator) GenerateContent(
	ctx context.Context,
	_ string,
	_ []*genai.Content,
	_ *genai.GenerateContentConfig,
) (*genai.GenerateContentResponse, error) {
	close(g.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestRealProviderPropagatesInFlightCancellation(t *testing.T) {
	generator := &blockingContentGenerator{started: make(chan struct{})}
	p := &RealProvider{client: generator, model: "conformance-model"}

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := p.Execute(ctx, newTextGenerateRequest(t, "cancel during generation"))
		result <- err
	}()

	select {
	case <-generator.started:
	case <-time.After(5 * time.Second):
		t.Fatal("GenAI client did not begin generation")
	}

	cancel()

	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Execute error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("provider did not return after in-flight cancellation")
	}
}

func TestRealProviderPropagatesInFlightDeadline(t *testing.T) {
	generator := &blockingContentGenerator{started: make(chan struct{})}
	p := &RealProvider{client: generator, model: "conformance-model"}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	result := make(chan error, 1)
	go func() {
		_, err := p.Execute(ctx, newTextGenerateRequest(t, "deadline during generation"))
		result <- err
	}()

	select {
	case <-generator.started:
	case <-time.After(5 * time.Second):
		t.Fatal("GenAI client did not begin generation")
	}

	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Execute error = %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("provider did not return after in-flight deadline")
	}
}
