//go:build windows
// +build windows

package core

import (
	"fmt"
	"golang.org/x/sys/windows"
)

// IsAdmin checks if the current process is running with administrator privileges on Windows
func IsAdmin() (bool, error) {
	var sid *windows.SID

	// Get the administrator group SID
	err := windows.AllocateAndInitializeSid(
		&windows.SECURITY_NT_AUTHORITY,
		2,
		windows.SECURITY_BUILTIN_DOMAIN_RID,
		windows.DOMAIN_ALIAS_RID_ADMINS,
		0, 0, 0, 0, 0, 0,
		&sid)
	if err != nil {
		return false, fmt.Errorf("failed to get admin SID: %w", err)
	}
	defer windows.FreeSid(sid)

	// Check if current token is a member of administrators group
	token := windows.Token(0)
	member, err := token.IsMember(sid)
	if err != nil {
		return false, fmt.Errorf("failed to check group membership: %w", err)
	}

	return member, nil
}

// RequireAdminMessage returns the user-friendly message for non-admin execution
func RequireAdminMessage() string {
	return `此安装程序需要管理员权限才能运行。

请按以下步骤操作：
1. 关闭当前安装程序
2. 右键点击安装程序图标
3. 选择"以管理员身份运行"

或者，您可以选择"便携模式"安装，无需管理员权限，但功能受限。`
}

// GetAdminRequiredError returns a detailed error for non-admin execution
func GetAdminRequiredError() error {
	return fmt.Errorf("administrator privileges required\n\n%s", RequireAdminMessage())
}
