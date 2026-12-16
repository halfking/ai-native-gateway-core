package casdoor

import (
	"fmt"
	"time"
)

// TenantFields represents mapped tenant fields from a Casdoor organization.
type TenantFields struct {
	TenantID    string
	Name        string
	DisplayName string
	Description string
	Status      string
	CreatedAt   time.Time
}

// UserFields represents mapped user fields from a Casdoor user.
type UserFields struct {
	UserID      string
	Username    string
	DisplayName string
	Email       string
	Phone       string
	Role        string
	TenantID    string
	Status      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// MapOrganizationToTenantFields maps a Casdoor organization to Gateway tenant fields.
// Follows Memora's pattern: Organization.Name → tenant_id
func MapOrganizationToTenantFields(org Organization) TenantFields {
	tenantID := org.Name
	name := org.Name
	displayName := org.DisplayName
	if displayName == "" {
		displayName = org.Name
	}

	description := ""
	if len(org.Tags) > 0 {
		description = org.Tags[0]
	}

	// Casdoor organizations are always active
	status := "active"

	createdAt := ParseTime(org.CreatedTime)

	return TenantFields{
		TenantID:    tenantID,
		Name:        name,
		DisplayName: displayName,
		Description: description,
		Status:      status,
		CreatedAt:   createdAt,
	}
}

// MapUserToUserFields maps a Casdoor user to Gateway user fields.
// orgName is passed explicitly for tenant_id mapping.
func MapUserToUserFields(user User, orgName string) UserFields {
	// User ID format: owner/username (e.g., "built-in/admin")
	userID := fmt.Sprintf("%s/%s", user.Owner, user.Name)
	username := user.Name
	displayName := user.DisplayName
	if displayName == "" {
		displayName = user.Name
	}

	// Map Casdoor admin flag to Gateway role
	role := "user"
	if user.IsAdmin {
		role = "admin"
	}

	// Map Casdoor forbidden status
	status := "active"
	if user.IsForbidden {
		status = "forbidden"
	}

	createdAt := ParseTime(user.CreatedTime)
	updatedAt := ParseTime(user.UpdatedTime)

	return UserFields{
		UserID:      userID,
		Username:    username,
		DisplayName: displayName,
		Email:       user.Email,
		Phone:       user.Phone,
		Role:        role,
		TenantID:    orgName,
		Status:      status,
		CreatedAt:   createdAt,
		UpdatedAt:   updatedAt,
	}
}

// ParseTime parses Casdoor's ISO8601 timestamp format.
// Returns zero time if parsing fails.
func ParseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}

	// Try RFC3339 format first (most common)
	t, err := time.Parse(time.RFC3339, s)
	if err == nil {
		return t
	}

	// Try alternative format with timezone
	t, err = time.Parse("2006-01-02T15:04:05Z07:00", s)
	if err == nil {
		return t
	}

	// Try format without timezone
	t, err = time.Parse("2006-01-02T15:04:05", s)
	if err == nil {
		return t
	}

	// Return zero time if all formats fail
	return time.Time{}
}
