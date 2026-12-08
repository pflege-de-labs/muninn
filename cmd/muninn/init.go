package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/pflege-de-labs/muninn/internal/remote"
	"go.yaml.in/yaml/v3"
)

const configTemplate = `# muninn config; every key is also a CLI flag.
# remote: s3://my-bucket/muninn     # or file:///Volumes/nas/muninn; omit = local only
# s3:
#   region: eu-central-1
#   endpoint: ""                    # for MinIO/R2/etc.
#   path-style: false
#   profile: ""
# sync-interval: 5m
`

type InitCmd struct{}

// fileConfig mirrors the config keys init writes; S3Config itself has no yaml tags (kong derives them).
type fileConfig struct {
	Remote string `yaml:"remote,omitempty"`
	S3     struct {
		Region    string `yaml:"region,omitempty"`
		Endpoint  string `yaml:"endpoint,omitempty"`
		PathStyle bool   `yaml:"path-style,omitempty"`
		Profile   string `yaml:"profile,omitempty"`
	} `yaml:"s3,omitempty"`
}

func newFileConfig(remoteURL string, s remote.S3Config) (c fileConfig) {
	c.Remote = remoteURL
	c.S3.Region, c.S3.Endpoint, c.S3.PathStyle, c.S3.Profile = s.Region, s.Endpoint, s.PathStyle, s.Profile
	return c
}

// renderConfig keeps template examples only for keys that are not set.
func renderConfig(c fileConfig) ([]byte, error) {
	if c == (fileConfig{}) {
		return []byte(configTemplate), nil
	}
	body, err := yaml.Marshal(c)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(configTemplate, "\n"), "\n")
	out := lines[0] + "\n" + string(body) + "\n"
	for i, l := range lines[1:] {
		switch {
		case i == 0 && c.Remote != "":
		case i >= 1 && i <= 5 && c.S3 != (fileConfig{}).S3:
		default:
			out += l + "\n"
		}
	}
	return []byte(out), nil
}

// checkConfig fails when an existing config disagrees with the flags, since init never edits it.
func checkConfig(path string, data []byte, want fileConfig) error {
	var have fileConfig
	if err := yaml.Unmarshal(data, &have); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	switch {
	case have.Remote != want.Remote:
		return fmt.Errorf("config %s exists and does not match the given flags (remote: file has %q, flag %q); edit it instead", path, have.Remote, want.Remote)
	case have.S3 != want.S3:
		return fmt.Errorf("config %s exists and does not match the given flags (s3 settings); edit it instead", path)
	}
	return nil
}

func (InitCmd) Run(g *Globals, r *rt) error {
	cfgDir := filepath.Dir(g.KeyFile)
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return err
	}
	cfg := filepath.Join(cfgDir, "config.yaml")
	want := newFileConfig(g.Remote, g.S3)
	existing, err := os.ReadFile(cfg) // #nosec G304 -- path is under the user config dir
	switch {
	case err == nil:
		if err := checkConfig(cfg, existing, want); err != nil {
			return err
		}
	case errors.Is(err, os.ErrNotExist):
		content, err := renderConfig(want)
		if err != nil {
			return err
		}
		if err := writeNew(cfg, content, 0o644); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if g.Remote != "" {
			fmt.Fprintf(r.out, "wrote remote %s to %s\n", g.Remote, cfg)
		}
	default:
		return err
	}
	st, err := g.openStore()
	if err != nil {
		return err
	}
	if err := st.Close(); err != nil {
		return err
	}

	id, err := age.GenerateX25519Identity()
	if err != nil {
		return err
	}
	keyText := fmt.Sprintf("# created: %s\n# public key: %s\n%s\n", time.Now().UTC().Format(time.RFC3339), id.Recipient(), id)
	switch err := writeNew(g.KeyFile, []byte(keyText), 0o600); {
	case err == nil:
		fmt.Fprintf(r.out, "created key %s\n", g.KeyFile)
	case errors.Is(err, os.ErrExist):
		fmt.Fprintf(r.out, "key exists: %s\n", g.KeyFile)
	default:
		return err
	}
	fmt.Fprintf(r.out, "config: %s\ndatabase: %s\n\n", cfg, filepath.Join(g.DataDir, "muninn.db"))
	fmt.Fprintf(r.out, "To sync, copy %s to the same path on your other machines before their first sync.\n\n", g.KeyFile)
	fmt.Fprint(r.out, `Register with your agent:
  claude mcp add --scope user muninn -- muninn mcp
  codex mcp add muninn -- muninn mcp
  Cursor: add {"mcpServers":{"muninn":{"command":"muninn","args":["mcp"]}}} to ~/.cursor/mcp.json
`)
	return nil
}

// writeNew fails with os.ErrExist rather than overwrite, so the key can never be clobbered.
func writeNew(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode) // #nosec G304 -- path is under the user config dir
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
