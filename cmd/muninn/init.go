package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"filippo.io/age"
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

func (InitCmd) Run(g *Globals, r *rt) error {
	cfgDir := filepath.Dir(g.KeyFile)
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return err
	}
	cfg := filepath.Join(cfgDir, "config.yaml")
	if err := writeNew(cfg, []byte(configTemplate), 0o644); err != nil && !errors.Is(err, os.ErrExist) {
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
