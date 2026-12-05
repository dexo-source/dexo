package auth

import "dexo/internal/client/model"

// RegisterDTO 是凭据注册的输入，不包含平台验证后获取的账号信息。
type RegisterDTO struct {
	Name     string
	Platform model.Platform
	Token    string `json:"-"`
}

type UseDTO struct {
	ProjectDir     string
	CredentialName string
}
