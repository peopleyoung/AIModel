// Package harness contains product configuration for the bundled DeepSeek Harness.
package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

const Version = "0.2.2-alpha.2"

type Claim struct {
	Attempt      int32  `json:"attempt"`
	DispatchedAt string `json:"dispatched_at"`
}

type Config struct {
	WriteFiles bool `json:"write_files"`
	Shell      bool `json:"shell"`
}

type Limits struct {
	WriteFiles bool `json:"write_files"`
	Shell      bool `json:"shell"`
}

func Parse(raw []byte) (Config, error) {
	var config Config
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return config, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 32768 || raw[0] != '{' || decoder.Decode(&config) != nil || decoder.Decode(new(any)) != io.EOF {
		return Config{}, errors.New("invalid Harness configuration; only write_files and shell are supported; migrate retired remote services")
	}
	return config, nil
}
func (c Config) Check(l Limits) error {
	if c.WriteFiles && !l.WriteFiles {
		return errors.New("file writes are disabled by the runtime owner")
	}
	if c.Shell && !l.Shell {
		return errors.New("shell execution is disabled by the runtime owner")
	}
	return nil
}

type Distribution struct {
	Root      string
	Node      string
	Entry     string
	Lifecycle string
}

// DistributionAt resolves only an explicitly managed directory, never PATH.
func DistributionAt(root string) (Distribution, error) {
	if !filepath.IsAbs(root) {
		return Distribution{}, errors.New("Harness distribution must have an absolute path")
	}
	name := "node"
	if os.PathSeparator == '\\' {
		name = "node.exe"
	}
	d := Distribution{Root: root, Node: filepath.Join(root, "node", "bin", name), Entry: filepath.Join(root, "node_modules", "@deepseek-ai", "dsh", "lib", "bin.js"), Lifecycle: filepath.Join(root, "plugins", "lifecycle.mjs")}
	var manifest struct {
		HarnessVersion string `json:"harness_version"`
		Protocol       int    `json:"protocol"`
		NodeVersion    string `json:"node_version"`
		Platform       string `json:"platform"`
		Arch           string `json:"arch"`
	}
	platform := runtime.GOOS
	if platform == "windows" {
		platform = "win32"
	}
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	raw, err := os.ReadFile(filepath.Join(root, "manifest.json"))
	if err != nil || json.Unmarshal(raw, &manifest) != nil || manifest.HarnessVersion != Version || manifest.Protocol != 1 || manifest.NodeVersion != "24.9.0" || manifest.Platform != platform || manifest.Arch != arch {
		return d, errors.New("Harness distribution is missing or incompatible; install the complete Multica runtime package")
	}
	for _, path := range []string{d.Node, d.Entry, d.Lifecycle} {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return d, errors.New("Harness distribution is incomplete; reinstall the Multica runtime package")
		}
	}
	return d, nil
}
