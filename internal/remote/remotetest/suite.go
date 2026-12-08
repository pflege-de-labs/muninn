// Package remotetest is the conformance suite every ObjectStore must pass.
package remotetest

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"reflect"
	"testing"
)

// Store mirrors remote.ObjectStore; redeclared so in-package tests can import this without a cycle.
type Store interface {
	Put(ctx context.Context, key string, data []byte) error
	Get(ctx context.Context, key string) ([]byte, error)
	List(ctx context.Context, prefix string) ([]string, error)
}

func Run(t *testing.T, s Store) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	t.Run("roundtrip", func(t *testing.T) {
		must(s.Put(ctx, "ops/m1/a", []byte("hello")))
		got, err := s.Get(ctx, "ops/m1/a")
		must(err)
		if !bytes.Equal(got, []byte("hello")) {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("missing", func(t *testing.T) {
		if _, err := s.Get(ctx, "nope/missing"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("want ErrNotExist, got %v", err)
		}
	})
	t.Run("overwrite", func(t *testing.T) {
		must(s.Put(ctx, "ops/m1/o", []byte("one")))
		must(s.Put(ctx, "ops/m1/o", []byte("two")))
		got, err := s.Get(ctx, "ops/m1/o")
		must(err)
		if string(got) != "two" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("list", func(t *testing.T) {
		for _, k := range []string{"lst/m2/b", "lst/m1/c", "lst/m1/a", "other/x"} {
			must(s.Put(ctx, k, []byte("x")))
		}
		got, err := s.List(ctx, "lst/")
		must(err)
		if want := []string{"lst/m1/a", "lst/m1/c", "lst/m2/b"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v want %v", got, want)
		}
		got, err = s.List(ctx, "lst/m1/")
		must(err)
		if want := []string{"lst/m1/a", "lst/m1/c"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v want %v", got, want)
		}
		got, err = s.List(ctx, "empty/")
		must(err)
		if len(got) != 0 {
			t.Fatalf("got %v", got)
		}
	})
}
