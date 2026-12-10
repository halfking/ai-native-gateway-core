package file

import (
	"fmt"
	"path/filepath"
	"strings"
)

// SafeJoinPath safely joins a base directory with a user-provided path
// and ensures the result stays within the allowed directory.
// This prevents path traversal attacks like "../../../etc/passwd"
//
// Parameters:
//   - basePath: The trusted base directory (e.g., "/app/data/attachments")
//   - userPath: The user-provided path component (potentially malicious)
//
// Returns:
//   - The safe joined path
//   - An error if the path escapes the base directory
func SafeJoinPath(basePath, userPath string) (string, error) {
	if basePath == "" {
		return "", fmt.Errorf("base path cannot be empty")
	}
	
	if userPath == "" {
		return "", fmt.Errorf("user path cannot be empty")
	}
	
	// Clean the base path to remove any ".." or redundant separators
	cleanBase := filepath.Clean(basePath)
	
	// Resolve symlinks in the base path to get the real path
	// This handles cases like /var -> /private/var on macOS
	realBase, err := filepath.EvalSymlinks(cleanBase)
	if err != nil {
		// If base path doesn't exist, use the cleaned version
		realBase = cleanBase
	}
	
	// Clean the user path to normalize it
	cleanUser := filepath.Clean(userPath)
	
	// Join the paths
	joined := filepath.Join(realBase, cleanUser)
	
	// Resolve any symlinks to prevent symlink-based escapes
	resolved, err := filepath.EvalSymlinks(joined)
	if err != nil {
		// If EvalSymlinks fails (file doesn't exist), validate using string prefix check
		// This allows validating paths before files are created
		resolved = joined
	}
	
	// Ensure the resolved path is still within the base directory
	// Use filepath.Clean on both to ensure consistent comparison
	resolvedClean := filepath.Clean(resolved)
	realBaseClean := filepath.Clean(realBase)
	
	// The resolved path must start with the base path
	if !strings.HasPrefix(resolvedClean, realBaseClean) {
		return "", fmt.Errorf("path traversal detected: resolved path %s escapes base %s", resolvedClean, realBaseClean)
	}
	
	// Additional check: ensure no ".." remains in the relative portion
	relPath, err := filepath.Rel(realBaseClean, resolvedClean)
	if err != nil {
		return "", fmt.Errorf("failed to compute relative path: %w", err)
	}
	
	if strings.HasPrefix(relPath, "..") {
		return "", fmt.Errorf("path traversal detected: relative path contains '..'")
	}
	
	return resolved, nil
}

// ValidateFilePath validates that a file path is safe to use
// This is a helper function that checks for common path traversal patterns
func ValidateFilePath(path string) error {
	if path == "" {
		return fmt.Errorf("path cannot be empty")
	}
	
	// Check for null bytes (can bypass some security checks)
	if strings.Contains(path, "\x00") {
		return fmt.Errorf("path contains null byte")
	}
	
	// Check for absolute path attempts on user input
	if filepath.IsAbs(path) {
		return fmt.Errorf("absolute paths are not allowed in user input")
	}
	
	// Clean the path and check for suspicious patterns
	cleaned := filepath.Clean(path)
	
	// Check if cleaned path starts with ".." (escaping)
	if strings.HasPrefix(cleaned, "..") {
		return fmt.Errorf("path traversal pattern detected")
	}
	
	return nil
}

// ServeFile safely serves a file from a base directory
// This is a convenience wrapper around SafeJoinPath
func ServeFile(baseDir, requestedPath string) (string, error) {
	// First validate the requested path
	if err := ValidateFilePath(requestedPath); err != nil {
		return "", fmt.Errorf("invalid requested path: %w", err)
	}
	
	// Then safely join with base directory
	safePath, err := SafeJoinPath(baseDir, requestedPath)
	if err != nil {
		return "", fmt.Errorf("path traversal blocked: %w", err)
	}
	
	return safePath, nil
}
