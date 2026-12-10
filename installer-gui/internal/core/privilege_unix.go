//go:build !windows
// +build !windows

package core

import (
	"fmt"
	"os"
)

// IsAdmin checks if the current process is running with administrator privileges
// On Unix systems, this checks if the user is root (UID 0)
func IsAdmin() (bool, error) {
	return os.Geteuid() == 0, nil
}

// RequireAdminMessage returns the user-friendly message for non-admin execution
func RequireAdminMessage() string {
	return `此安装程序需要管理员权限才能运行。

请使用 sudo 运行安装程序：
  sudo ./llm-gateway-installer

或者，您可以选择"便携模式"安装，无需管理员权限，但功能受限。`
}

// GetAdminRequiredError returns a detailed error for non-admin execution
func GetAdminRequiredError() error {
	return fmt.Errorf("administrator privileges required\n\n%s", RequireAdminMessage())
}
