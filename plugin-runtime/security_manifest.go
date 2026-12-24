package pluginruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/kaixuan/llm-gateway/sdk/secplug"
)

// SecurityManifestFilename is the optional companion security declaration
// placed next to plugin-manifest.json.
const SecurityManifestFilename = "security.json"

// LoadSecurityManifest loads and validates the optional security.json that sits
// beside manifestPath. A missing file is not an error (nil, nil): most plugins
// are not security plugins. When present, the manifest must pass the shared
// sdk/secplug validation for the default profile and, for security_class
// plugins, the bank profile (which forbids fail_open).
func LoadSecurityManifest(manifestPath string) (*secplug.SecurityManifest, error) {
	dir := filepath.Dir(manifestPath)
	path := filepath.Join(dir, SecurityManifestFilename)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", SecurityManifestFilename, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var m secplug.SecurityManifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", SecurityManifestFilename, err)
	}
	// A security manifest must contain exactly one JSON document: reject any
	// trailing tokens so a second object cannot smuggle extra fields past the
	// strict decoder above.
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, fmt.Errorf("parse %s: unexpected trailing JSON value", SecurityManifestFilename)
		}
		return nil, fmt.Errorf("parse %s: %w", SecurityManifestFilename, err)
	}
	if err := m.Validate(secplug.ProfileDefault); err != nil {
		return nil, fmt.Errorf("%s: %w", SecurityManifestFilename, err)
	}
	if m.SecurityClass {
		if err := m.Validate(secplug.ProfileBank); err != nil {
			return nil, fmt.Errorf("%s (bank profile): %w", SecurityManifestFilename, err)
		}
	}
	return &m, nil
}

// validateSecurityManifestIdentity cross-checks security.json against the
// plugin manifest: identity and capability must agree with what the plugin
// declares in plugin-manifest.json.
func validateSecurityManifestIdentity(m *Manifest, sec *secplug.SecurityManifest) error {
	if m == nil || sec == nil {
		return nil
	}
	if sec.PluginID != m.PluginID {
		return fmt.Errorf("%s plugin_id %q does not match plugin-manifest.json plugin_id %q",
			SecurityManifestFilename, sec.PluginID, m.PluginID)
	}
	// capability_id must always be declared by the manifest, including when
	// the manifest provides list is empty (an empty list cannot authorize any
	// capability).
	if !slices.Contains(m.Provides, sec.CapabilityID) {
		return fmt.Errorf("%s capability_id %q is not declared in plugin-manifest.json provides %v",
			SecurityManifestFilename, sec.CapabilityID, m.Provides)
	}
	return nil
}
