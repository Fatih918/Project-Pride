package configuration

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSQLiteStoreListPageUsesStableReferenceOrdering(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(ctx, "file:"+filepath.Join(t.TempDir(), "config.db"))
	if err != nil {
		t.Fatalf("open configuration store: %v", err)
	}
	defer store.Close()

	if _, err := store.db.Exec(`CREATE TABLE credentials (ref TEXT PRIMARY KEY, value BLOB NOT NULL);`); err != nil {
		t.Fatalf("create credential reference fixture: %v", err)
	}
	if _, err := store.db.Exec(`INSERT INTO credentials (ref, value) VALUES (?, ?)`, "cred-z", []byte("encrypted-payload-fixture")); err != nil {
		t.Fatalf("insert credential reference fixture: %v", err)
	}

	for _, item := range []AIConfiguration{
		{Ref: "cfg-z", Name: "Z", Type: "local", ImplementationRef: "ollama", CredentialRef: "cred-z"},
		{Ref: "cfg-a", Name: "A", Type: "remote", ImplementationRef: "openai", Enabled: true},
		{Ref: "cfg-m", Name: "M", Type: "remote", ImplementationRef: "gemini", ConnectionParameters: map[string]any{"private": "not-read-by-list"}},
	} {
		if err := store.Create(ctx, item); err != nil {
			t.Fatalf("create %s: %v", item.Ref, err)
		}
	}

	first, err := store.ListPage(ctx, "", 2)
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(first) != 2 || first[0].Ref != "cfg-a" || first[1].Ref != "cfg-m" {
		t.Fatalf("first page refs = %#v, want [cfg-a cfg-m]", refs(first))
	}
	if !first[0].Enabled || first[0].CredentialRef != "" {
		t.Fatalf("first row metadata = %#v", first[0])
	}
	second, err := store.ListPage(ctx, first[1].Ref, 2)
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if len(second) != 1 || second[0].Ref != "cfg-z" || second[0].CredentialRef != "cred-z" {
		t.Fatalf("second page = %#v, want cfg-z with opaque credential ref", second)
	}
	empty, err := store.ListPage(ctx, second[0].Ref, 2)
	if err != nil {
		t.Fatalf("empty page: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("final page = %#v, want empty", empty)
	}
}

func refs(items []AIConfiguration) []string {
	result := make([]string, 0, len(items))
	for _, item := range items {
		result = append(result, item.Ref)
	}
	return result
}
