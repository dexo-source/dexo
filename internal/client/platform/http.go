package platform

import (
	"net/http"
	"time"

	"github.com/go-resty/resty/v2"
)

// NewHTTPClient 创建各平台共用的 HTTP 客户端，关闭重试、调试输出和重定向。
func NewHTTPClient(transport http.RoundTripper) *resty.Client {
	if transport == nil {
		transport = http.DefaultTransport
	}
	return resty.NewWithClient(&http.Client{Transport: transport}).
		SetTimeout(10*time.Second).
		SetRetryCount(0).
		SetDebug(false).
		SetHeader("User-Agent", "dexo").
		SetRedirectPolicy(resty.RedirectPolicyFunc(func(req *http.Request, via []*http.Request) error {
			// 保留原始重定向响应，不向其他地址继续发送认证信息。
			return http.ErrUseLastResponse
		}))
}
