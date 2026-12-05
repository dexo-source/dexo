// Package model 定义客户端数据库表的模型映射。
package model

import "time"

// Platform 表示凭据所属的代码托管平台。
type Platform string

const (
	PlatformGitHub Platform = "github"
	PlatformGitLab Platform = "gitlab"
)

// Credential 是一条本地凭据，项目通过唯一名称引用它。
// 不嵌入 gorm.Model，避免引入不需要的软删除字段。
type Credential struct {
	ID        int64     `gorm:"primaryKey"` // 本地记录 ID，不是平台用户 ID。
	Name      string    `gorm:"not null;uniqueIndex;check:chk_credentials_name,length(trim(name)) > 0"`
	Platform  Platform  `gorm:"not null;check:chk_credentials_platform,platform IN ('github','gitlab')"`
	Username  string    `gorm:"not null"`                                                              // 平台返回的账号名，仅供展示。
	Token     string    `gorm:"not null;check:chk_credentials_token,length(trim(token)) > 0" json:"-"` // 明文保存，不应输出到日志或界面。
	CreatedAt time.Time `gorm:"not null"`                                                              // GORM 自动维护时间字段。
	UpdatedAt time.Time `gorm:"not null"`
}
