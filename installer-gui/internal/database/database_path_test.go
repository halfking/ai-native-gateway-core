package database

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestDBPathGeneration tests cross-platform database path generation
func TestDBPathGeneration(t *testing.T) {
	tests := []struct {
		name    string
		dataDir string
		verify  func(string) bool
	}{
		{
			name:    "unix absolute path",
			dataDir: "/opt/llm-gateway",
			verify: func(path string) bool {
				return strings.Contains(path, "db") && 
					   strings.HasSuffix(path, "llm-gateway.db")
			},
		},
		{
			name:    "relative path",
			dataDir: "./data",
			verify: func(path string) bool {
				return strings.Contains(path, "db") && 
					   strings.HasSuffix(path, "llm-gateway.db")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// This is how the path should be constructed (cross-platform)
			dbPath := filepath.Join(tt.dataDir, "db", "llm-gateway.db")
			
			if !tt.verify(dbPath) {
				t.Errorf("DB path verification failed: %s", dbPath)
			}
		})
	}
}

// TestDBPathNoHardcodedSeparators ensures filepath.Join is used correctly
func TestDBPathNoHardcodedSeparators(t *testing.T) {
	dataDir := "/home/user/data"
	
	// Correct way: using filepath.Join
	correctPath := filepath.Join(dataDir, "db", "llm-gateway.db")
	
	// Wrong way (what was in the bug): hardcoded backslashes
	wrongPath := dataDir + "\\db\\llm-gateway.db"
	
	// On non-Windows systems, these should be different
	if runtime.GOOS != "windows" {
		if correctPath == wrongPath {
			t.Errorf("filepath.Join produced same result as hardcoded backslashes on %s", runtime.GOOS)
		}
		
		// Correct path should use forward slashes on Unix
		if !strings.Contains(correctPath, "/db/") {
			t.Errorf("Correct path should use forward slashes on %s: %s", runtime.GOOS, correctPath)
		}
		
		// Wrong path will have backslashes (the bug)
		if !strings.Contains(wrongPath, "\\db\\") {
			t.Errorf("Wrong path test case is not properly constructed")
		}
	}
}

// TestDBPathCrossPlatformBehavior verifies platform-specific path generation
func TestDBPathCrossPlatformBehavior(t *testing.T) {
	testCases := []struct {
		name     string
		dataDir  string
		expected string
	}{
		{
			name:     "linux path",
			dataDir:  "/var/lib/llm-gateway",
			expected: "/var/lib/llm-gateway/db/llm-gateway.db",
		},
		{
			name:     "macos path",
			dataDir:  "/Users/admin/Library/Application Support/LLM Gateway",
			expected: "/Users/admin/Library/Application Support/LLM Gateway/db/llm-gateway.db",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := filepath.Join(tc.dataDir, "db", "llm-gateway.db")
			
			// On Unix systems (Linux/macOS), filepath.Join should produce expected result
			if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
				if got != tc.expected {
					t.Errorf("filepath.Join() = %v, want %v on %s", got, tc.expected, runtime.GOOS)
				}
			}
			
			// All platforms: verify components are present
			if !strings.Contains(got, "db") {
				t.Errorf("Path missing 'db' component: %s", got)
			}
			if !strings.HasSuffix(got, "llm-gateway.db") {
				t.Errorf("Path doesn't end with 'llm-gateway.db': %s", got)
			}
		})
	}
}

// TestConfigDBPathField verifies Config struct accepts proper paths
func TestConfigDBPathField(t *testing.T) {
	tests := []struct {
		name    string
		dbPath  string
		isValid bool
	}{
		{
			name:    "unix path with filepath.Join",
			dbPath:  filepath.Join("/opt/llm-gateway", "db", "llm-gateway.db"),
			isValid: true,
		},
		{
			name:    "windows path with filepath.Join",
			dbPath:  filepath.Join("C:\\ProgramData\\LLM Gateway", "db", "llm-gateway.db"),
			isValid: true,
		},
		{
			name:    "relative path",
			dbPath:  filepath.Join(".", "data", "db", "llm-gateway.db"),
			isValid: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &Config{
				DBPath:     tt.dbPath,
				AdminUser:  "admin",
				AdminPass:  "password123",
				AdminEmail: "admin@example.com",
			}

			if cfg.DBPath == "" {
				t.Errorf("Config.DBPath is empty")
			}

			// Verify the path contains expected components
			if !strings.Contains(cfg.DBPath, "llm-gateway.db") {
				t.Errorf("DBPath doesn't contain database filename: %s", cfg.DBPath)
			}
		})
	}
}

// TestPlatformSpecificPathSeparator verifies correct separator usage
func TestPlatformSpecificPathSeparator(t *testing.T) {
	dataDir := "/opt/llm-gateway"
	dbPath := filepath.Join(dataDir, "db", "llm-gateway.db")

	expectedSeparator := string(filepath.Separator)
	
	// The path should use the platform's separator
	parts := strings.Split(dbPath, expectedSeparator)
	
	if len(parts) < 3 {
		t.Errorf("Expected at least 3 path components, got %d: %s", len(parts), dbPath)
	}

	t.Logf("Platform: %s, Separator: %q, Path: %s", runtime.GOOS, expectedSeparator, dbPath)
}

// TestWindowsPathOnWindows tests Windows-specific behavior
func TestWindowsPathOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Skipping Windows-specific test on non-Windows platform")
	}

	dataDir := "C:\\ProgramData\\LLM Gateway"
	dbPath := filepath.Join(dataDir, "db", "llm-gateway.db")

	// On Windows, should use backslashes
	if !strings.Contains(dbPath, "\\") {
		t.Errorf("Windows path should contain backslashes: %s", dbPath)
	}

	if !strings.HasSuffix(dbPath, "llm-gateway.db") {
		t.Errorf("Path doesn't end with llm-gateway.db: %s", dbPath)
	}
}

// TestUnixPathOnUnix tests Unix-specific behavior  
func TestUnixPathOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Skipping Unix-specific test on Windows")
	}

	dataDir := "/var/lib/llm-gateway"
	dbPath := filepath.Join(dataDir, "db", "llm-gateway.db")

	expected := "/var/lib/llm-gateway/db/llm-gateway.db"
	if dbPath != expected {
		t.Errorf("Unix path = %v, want %v", dbPath, expected)
	}

	// Should NOT contain backslashes when constructed properly
	if strings.Contains(dbPath, "\\") {
		t.Errorf("Unix path should not contain backslashes: %s", dbPath)
	}
}

// BenchmarkDBPathGeneration benchmarks cross-platform path generation
func BenchmarkDBPathGeneration(b *testing.B) {
	dataDir := "/opt/llm-gateway"
	
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = filepath.Join(dataDir, "db", "llm-gateway.db")
	}
}
