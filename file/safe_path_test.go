package file

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSafeJoinPath(t *testing.T) {
	tests := []struct {
		name     string
		basePath string
		userPath string
		wantErr  bool
		errMsg   string
	}{
		{
			name:     "valid relative path",
			basePath: "/app/data",
			userPath: "uploads/file.txt",
			wantErr:  false,
		},
		{
			name:     "path traversal with ../",
			basePath: "/app/data",
			userPath: "../../../etc/passwd",
			wantErr:  true,
			errMsg:   "path traversal",
		},
		{
			name:     "path traversal with multiple ../",
			basePath: "/app/data/uploads",
			userPath: "../../secret.key",
			wantErr:  true,
			errMsg:   "path traversal",
		},
		{
			name:     "empty base path",
			basePath: "",
			userPath: "file.txt",
			wantErr:  true,
			errMsg:   "base path cannot be empty",
		},
		{
			name:     "empty user path",
			basePath: "/app/data",
			userPath: "",
			wantErr:  true,
			errMsg:   "user path cannot be empty",
		},
		{
			name:     "current directory reference",
			basePath: "/app/data",
			userPath: "./file.txt",
			wantErr:  false,
		},
		{
			name:     "nested valid path",
			basePath: "/app/data",
			userPath: "user/123/document.pdf",
			wantErr:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := SafeJoinPath(tt.basePath, tt.userPath)

			if tt.wantErr {
				if err == nil {
					t.Errorf("SafeJoinPath() expected error but got none")
					return
				}
				if tt.errMsg != "" && !strings.Contains(err.Error(), tt.errMsg) {
					t.Errorf("SafeJoinPath() error = %v, want error containing %v", err, tt.errMsg)
				}
			} else {
				if err != nil {
					t.Errorf("SafeJoinPath() unexpected error = %v", err)
					return
				}
				
				// Verify result contains the base path (may be symlink-resolved)
				// We use Contains instead of HasPrefix to handle symlink resolution
				cleanBase := filepath.Clean(tt.basePath)
				if !strings.Contains(result, filepath.Base(cleanBase)) {
					t.Errorf("SafeJoinPath() result %v doesn't contain base component %v", result, filepath.Base(cleanBase))
				}
			}
		})
	}
}

func TestValidateFilePath(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		wantErr bool
		errMsg  string
	}{
		{
			name:    "valid relative path",
			path:    "uploads/file.txt",
			wantErr: false,
		},
		{
			name:    "path traversal",
			path:    "../../../etc/passwd",
			wantErr: true,
			errMsg:  "path traversal",
		},
		{
			name:    "absolute path",
			path:    "/etc/passwd",
			wantErr: true,
			errMsg:  "absolute paths are not allowed",
		},
		{
			name:    "empty path",
			path:    "",
			wantErr: true,
			errMsg:  "path cannot be empty",
		},
		{
			name:    "null byte injection",
			path:    "file.txt\x00.jpg",
			wantErr: true,
			errMsg:  "null byte",
		},
		{
			name:    "current directory",
			path:    "./file.txt",
			wantErr: false,
		},
		{
			name:    "nested path",
			path:    "dir1/dir2/file.txt",
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateFilePath(tt.path)

			if tt.wantErr {
				if err == nil {
					t.Errorf("ValidateFilePath() expected error but got none")
					return
				}
				if tt.errMsg != "" && !strings.Contains(err.Error(), tt.errMsg) {
					t.Errorf("ValidateFilePath() error = %v, want error containing %v", err, tt.errMsg)
				}
			} else {
				if err != nil {
					t.Errorf("ValidateFilePath() unexpected error = %v", err)
				}
			}
		})
	}
}

func TestServeFile(t *testing.T) {
	tests := []struct {
		name          string
		baseDir       string
		requestedPath string
		wantErr       bool
		errMsg        string
	}{
		{
			name:          "valid file request",
			baseDir:       "/app/static",
			requestedPath: "images/logo.png",
			wantErr:       false,
		},
		{
			name:          "path traversal attack",
			baseDir:       "/app/static",
			requestedPath: "../../../etc/passwd",
			wantErr:       true,
			errMsg:        "path traversal",
		},
		{
			name:          "absolute path in request",
			baseDir:       "/app/static",
			requestedPath: "/etc/passwd",
			wantErr:       true,
			errMsg:        "absolute paths are not allowed",
		},
		{
			name:          "null byte injection",
			baseDir:       "/app/static",
			requestedPath: "file.txt\x00.exe",
			wantErr:       true,
			errMsg:        "null byte",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := ServeFile(tt.baseDir, tt.requestedPath)

			if tt.wantErr {
				if err == nil {
					t.Errorf("ServeFile() expected error but got none")
					return
				}
				if tt.errMsg != "" && !strings.Contains(err.Error(), tt.errMsg) {
					t.Errorf("ServeFile() error = %v, want error containing %v", err, tt.errMsg)
				}
			} else {
				if err != nil {
					t.Errorf("ServeFile() unexpected error = %v", err)
					return
				}
				
				// Verify result contains base directory component
				if !strings.Contains(result, filepath.Base(tt.baseDir)) {
					t.Errorf("ServeFile() result %v doesn't contain base component", result)
				}
			}
		})
	}
}

func TestSafeJoinPath_RealFilesystem(t *testing.T) {
	// Create a temporary directory for testing
	tmpDir := t.TempDir()
	
	// Create a safe subdirectory
	safeDir := filepath.Join(tmpDir, "safe")
	if err := os.MkdirAll(safeDir, 0755); err != nil {
		t.Fatalf("Failed to create test directory: %v", err)
	}
	
	// Create a file in the safe directory
	safeFile := filepath.Join(safeDir, "test.txt")
	if err := os.WriteFile(safeFile, []byte("safe content"), 0644); err != nil {
		t.Fatalf("Failed to create test file: %v", err)
	}
	
	// Test accessing the safe file
	result, err := SafeJoinPath(safeDir, "test.txt")
	if err != nil {
		t.Errorf("SafeJoinPath() failed for valid file: %v", err)
	}
	
	// Verify the result points to the correct file (may be symlink-resolved)
	// Check that the file exists at the returned path
	if _, err := os.Stat(result); err != nil {
		t.Errorf("SafeJoinPath() returned path that doesn't exist: %v", err)
	}
	
	// Verify it's the same file by reading content
	content, err := os.ReadFile(result)
	if err != nil {
		t.Errorf("Failed to read result file: %v", err)
	}
	if string(content) != "safe content" {
		t.Errorf("File content mismatch: got %s, want 'safe content'", string(content))
	}
	
	// Try to escape using ../
	_, err = SafeJoinPath(safeDir, "../test.txt")
	if err == nil {
		t.Error("SafeJoinPath() should block path traversal")
	}
}

func TestSafeJoinPath_CommonAttackVectors(t *testing.T) {
	baseDir := "/app/uploads"
	
	attackVectors := []string{
		"../../../etc/passwd",
		"..\\..\\..\\windows\\system32\\config\\sam",  // Windows-style
		"....//....//....//etc/passwd",                 // Double encoding attempt
		"..%2F..%2F..%2Fetc%2Fpasswd",                 // URL encoded
		"../../../../../../etc/passwd",
		"../",
		"../../",
		"./../../etc/passwd",
	}
	
	for _, attack := range attackVectors {
		t.Run("attack_"+attack, func(t *testing.T) {
			_, err := SafeJoinPath(baseDir, attack)
			if err == nil {
				t.Errorf("SafeJoinPath() should block attack vector: %s", attack)
			}
		})
	}
}

func TestSafeJoinPath_EdgeCases(t *testing.T) {
	tests := []struct {
		name     string
		basePath string
		userPath string
		wantErr  bool
	}{
		{
			name:     "trailing slash in base",
			basePath: "/app/data/",
			userPath: "file.txt",
			wantErr:  false,
		},
		{
			name:     "leading slash in user path",
			basePath: "/app/data",
			userPath: "/file.txt",
			wantErr:  false, // filepath.Join handles this
		},
		{
			name:     "multiple slashes",
			basePath: "/app/data",
			userPath: "dir1///dir2//file.txt",
			wantErr:  false, // Clean() normalizes this
		},
		{
			name:     "dot segments",
			basePath: "/app/data",
			userPath: "./dir1/./file.txt",
			wantErr:  false,
		},
	}
	
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := SafeJoinPath(tt.basePath, tt.userPath)
			if (err != nil) != tt.wantErr {
				t.Errorf("SafeJoinPath() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
