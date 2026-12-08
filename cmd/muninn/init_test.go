package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func (h *home) cfgPath() string { return filepath.Join(h.root, "config", "muninn", "config.yaml") }

func (h *home) loadCfg() fileConfig {
	b, err := os.ReadFile(h.cfgPath())
	if err != nil {
		h.t.Fatal(err)
	}
	var c fileConfig
	if err := yaml.Unmarshal(b, &c); err != nil {
		h.t.Fatal(err)
	}
	return c
}

func TestInitRemoteUsedBySync(t *testing.T) {
	h := newHome(t)
	url := "file://" + t.TempDir()
	if out := h.run("init", "--remote", url); !strings.Contains(out, "wrote remote "+url) {
		t.Fatal(out)
	}
	if c := h.loadCfg(); c.Remote != url {
		t.Fatalf("%+v", c)
	}
	if out := h.run("sync"); !strings.Contains(out, "pushed") {
		t.Fatal(out)
	}
}

func TestInitPersistsS3(t *testing.T) {
	h := newHome(t)
	h.run("init", "--remote", "s3://b/p", "--s3-region", "eu-central-1", "--s3-endpoint", "http://localhost:9000", "--s3-path-style")
	c := h.loadCfg()
	if c.Remote != "s3://b/p" || c.S3.Region != "eu-central-1" || c.S3.Endpoint != "http://localhost:9000" || !c.S3.PathStyle || c.S3.Profile != "" {
		t.Fatalf("%+v", c)
	}
	b, _ := os.ReadFile(h.cfgPath())
	if strings.Contains(string(b), "# remote:") || strings.Contains(string(b), "# s3:") {
		t.Fatalf("example repeated for set key:\n%s", b)
	}
	// the written config must load back through kong
	g, err := parseGlobals([]string{"sync"}, h.env)
	if err != nil || g.Remote != "s3://b/p" || g.S3.Region != "eu-central-1" || !g.S3.PathStyle {
		t.Fatalf("%v %+v", err, g)
	}
}

func TestInitPlainWritesTemplate(t *testing.T) {
	h := newHome(t)
	h.run("init")
	if b, _ := os.ReadFile(h.cfgPath()); string(b) != configTemplate {
		t.Fatalf("%s", b)
	}
}

func TestInitRemoteQuoting(t *testing.T) {
	h := newHome(t)
	url := "file:///tmp/a b#c"
	h.run("init", "--remote", url)
	if c := h.loadCfg(); c.Remote != url {
		t.Fatalf("%+v", c)
	}
}

func TestInitExistingConfig(t *testing.T) {
	h := newHome(t)
	h.run("init", "--remote", "file:///tmp/x")
	h.run("init", "--remote", "file:///tmp/x") // idempotent
	before, _ := os.ReadFile(h.cfgPath())
	_, _, err := run([]string{"init", "--remote", "file:///tmp/y"}, h.env)
	if err == nil || !strings.Contains(err.Error(), `"file:///tmp/x"`) || !strings.Contains(err.Error(), `"file:///tmp/y"`) {
		t.Fatalf("got %v", err)
	}
	if after, _ := os.ReadFile(h.cfgPath()); string(after) != string(before) {
		t.Fatal("config modified")
	}
}

func TestInitMismatchCreatesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg  string
		args []string
		want string
	}{
		"no remote in file": {"# nothing\n", []string{"--remote", "file:///tmp/y"}, "remote: file has"},
		"s3 differs":        {"remote: s3://b/p\ns3:\n  region: a\n", []string{"--remote", "s3://b/p", "--s3-region", "b"}, "s3 settings"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHome(t)
			if err := os.MkdirAll(filepath.Dir(h.cfgPath()), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(h.cfgPath(), []byte(tc.cfg), 0o644); err != nil {
				t.Fatal(err)
			}
			_, _, err := run(append([]string{"init"}, tc.args...), h.env)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v", err)
			}
			for _, p := range []string{h.keyPath(), h.dbPath()} {
				if _, err := os.Stat(p); err == nil {
					t.Fatalf("%s created", p)
				}
			}
		})
	}
}
