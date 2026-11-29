// Package models defines the row types the API returns. Field order follows
// prisma/schema.prisma so JSON output reads like the reference's.
package models

import (
	"encoding/json"
	"fmt"
	"time"
)

// Time wraps time.Time to marshal as ISO with milliseconds and Z, like
// JavaScript's Date#toISOString().
type Time struct{ T time.Time }

func (t Time) MarshalJSON() ([]byte, error) {
	return json.Marshal(t.T.UTC().Format("2006-01-02T15:04:05.000Z"))
}

// Scan implements sql.Scanner so pgx can decode timestamptz straight into a *Time.
func (t *Time) Scan(v any) error {
	if v == nil {
		t.T = time.Time{}
		return nil
	}
	if tv, ok := v.(time.Time); ok {
		t.T = tv
		return nil
	}
	return fmt.Errorf("models.Time: cannot scan %T", v)
}

func PtrTime(t time.Time) *Time { return &Time{T: t} }

func PtrTimeOrNil(valid bool, t time.Time) *Time {
	if !valid {
		return nil
	}
	return &Time{T: t}
}

type Website struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Domain          *string         `json:"domain"`
	ResetAt         *Time           `json:"resetAt"`
	UserID          *string         `json:"userId"`
	TeamID          *string         `json:"teamId"`
	CreatedBy       *string         `json:"createdBy"`
	CreatedAt       *Time           `json:"createdAt"`
	UpdatedAt       *Time           `json:"updatedAt"`
	DeletedAt       *Time           `json:"deletedAt"`
	RecorderEnabled bool            `json:"recorderEnabled"`
	ReplayConfig    json.RawMessage `json:"replayConfig"`
}

// WebsiteWithShare is what the API returns: the row plus the latest share slug.
type WebsiteWithShare struct {
	Website
	ShareID    *string  `json:"shareId"`
	User       *UserRef `json:"user,omitempty"`
	CreateUser *UserRef `json:"createUser,omitempty"`
}

type UserRef struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

type User struct {
	ID                string `json:"id"`
	Username          string `json:"username"`
	Password          string `json:"password,omitempty"`
	Role              string `json:"role"`
	CreatedAt         *Time  `json:"createdAt"`
	TwoFactorRequired bool   `json:"twoFactorRequired"`
}

type Team struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	AccessCode        *string `json:"accessCode"`
	LogoURL           *string `json:"logoUrl"`
	TwoFactorRequired bool    `json:"twoFactorRequired"`
	CreatedAt         *Time   `json:"createdAt"`
	UpdatedAt         *Time   `json:"updatedAt"`
	DeletedAt         *Time   `json:"deletedAt"`
}

type TeamUser struct {
	ID        string   `json:"id"`
	TeamID    string   `json:"teamId"`
	UserID    string   `json:"userId"`
	Role      string   `json:"role"`
	CreatedAt *Time    `json:"createdAt"`
	UpdatedAt *Time    `json:"updatedAt"`
	User      *UserRef `json:"user,omitempty"`
}

type Share struct {
	ID         string          `json:"id"`
	EntityID   string          `json:"entityId"`
	Name       string          `json:"name"`
	ShareType  int             `json:"shareType"`
	Slug       string          `json:"slug"`
	Parameters json.RawMessage `json:"parameters"`
	CreatedAt  *Time           `json:"createdAt"`
	UpdatedAt  *Time           `json:"updatedAt"`
}

type APIKey struct {
	ID         string `json:"id"`
	UserID     string `json:"-"`
	Name       string `json:"name"`
	KeyPrefix  string `json:"keyPrefix"`
	KeyHash    string `json:"keyHash,omitempty"`
	LastUsedAt *Time  `json:"lastUsedAt"`
	CreatedAt  *Time  `json:"createdAt"`
}

type Board struct {
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	UserID      *string         `json:"userId"`
	TeamID      *string         `json:"teamId"`
	CreatedAt   *Time           `json:"createdAt"`
	UpdatedAt   *Time           `json:"updatedAt"`
}

type TwoFactorAuth struct {
	ID        string `json:"id"`
	UserID    string `json:"userId"`
	Secret    string `json:"secret"`
	IsEnabled bool   `json:"isEnabled"`
	CreatedAt Time   `json:"createdAt"`
	UpdatedAt Time   `json:"updatedAt"`
}

type TwoFactorBackupCode struct {
	ID        string `json:"id"`
	UserID    string `json:"userId"`
	CodeHash  string `json:"codeHash"`
	Used      bool   `json:"used"`
	CreatedAt Time   `json:"createdAt"`
}

type TwoFactorOtpUsed struct {
	ID        string `json:"id"`
	UserID    string `json:"userId"`
	Otp       string `json:"otp"`
	ExpiresAt Time   `json:"expiresAt"`
}

type TwoFactorRateLimit struct {
	ID          string `json:"id"`
	UserID      string `json:"userId"`
	Attempts    int    `json:"attempts"`
	LockedUntil *Time  `json:"lockedUntil"`
	UpdatedAt   Time   `json:"updatedAt"`
}

// Page is the generic paged envelope: {data,count,page,pageSize,orderBy?,search?,isCapped?}.
type Page[T any] struct {
	Data     []T    `json:"data"`
	Count    int64  `json:"count"`
	Page     int    `json:"page"`
	PageSize int    `json:"pageSize"`
	OrderBy  string `json:"orderBy,omitempty"`
	Search   string `json:"search,omitempty"`
	IsCapped *bool  `json:"isCapped,omitempty"`
}

func NewPage[T any](data []T, count int64, page, pageSize int) Page[T] {
	if data == nil {
		data = []T{}
	}
	return Page[T]{Data: data, Count: count, Page: page, PageSize: pageSize}
}

// LastUsedAtMillis converts the nullable lastUsedAt to epoch milliseconds (0 when nil),
// matching `apiKey.lastUsedAt?.getTime() ?? 0` in src/lib/auth.ts.
func (a *APIKey) LastUsedAtMillis() int64 {
	if a.LastUsedAt == nil {
		return 0
	}
	return a.LastUsedAt.T.UnixMilli()
}

type Link struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	URL       string  `json:"url"`
	Slug      string  `json:"slug"`
	UserID    *string `json:"userId"`
	TeamID    *string `json:"teamId"`
	CreatedAt *Time   `json:"createdAt"`
	UpdatedAt *Time   `json:"updatedAt"`
	DeletedAt *Time   `json:"deletedAt"`
}

type Pixel struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Slug      string  `json:"slug"`
	UserID    *string `json:"userId"`
	TeamID    *string `json:"teamId"`
	CreatedAt *Time   `json:"createdAt"`
	UpdatedAt *Time   `json:"updatedAt"`
	DeletedAt *Time   `json:"deletedAt"`
}
