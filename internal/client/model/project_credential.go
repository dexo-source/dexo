package model

import "time"

// ProjectCredential 保存当前机器上项目与凭据的关联，不保存 Token。
type ProjectCredential struct {
	ProjectDir   string    `gorm:"primaryKey"`
	CredentialID int64     `gorm:"not null"`
	CreatedAt    time.Time `gorm:"not null"`
	UpdatedAt    time.Time `gorm:"not null"`
}
