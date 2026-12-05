package oauth

import "context"

// xaiClientID is the public desktop OAuth client_id registered with xAI.
// Reused because xAI rejects loopback OAuth from non-allowlisted clients.
const (
	xaiClientID           = "b1a00492-073a-47ea-816f-4c329264a828"
	xaiDeviceAuthorizeURL = "https://auth.x.ai/oauth2/device/code"
	xaiScope              = "openid profile email offline_access grok-cli:access api:access"
	xaiDeviceGrantType    = "urn:ietf:params:oauth:grant-type:device_code"
)

// XaiTokenURL is the xAI token endpoint (var so tests can redirect).
var XaiTokenURL = "https://auth.x.ai/oauth2/token"

// deviceCode is a pending device authorization (RFC 8628).
type deviceCode struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete,omitempty"`
	ExpiresIn               int64  `json:"expires_in"`
	Interval                int64  `json:"interval"` // seconds
}

// browserURL is the URL to open for the user during device auth.
func (d deviceCode) browserURL() string {
	if d.VerificationURIComplete != "" {
		return d.VerificationURIComplete
	}
	return d.VerificationURI
}

// deviceFlow is a pending xAI device authorization: the user opens the
// verification page and types the code zeta prints.
type deviceFlow struct {
	device deviceCode
}

func xaiBeginDevice(ctx context.Context) (Flow, error) {
	device, err := xaiStartDevice(ctx)
	if err != nil {
		return nil, err
	}
	return deviceFlow{device: device}, nil
}

func (f deviceFlow) URL() string      { return f.device.browserURL() }
func (f deviceFlow) UserCode() string { return f.device.UserCode }
func (deviceFlow) Close()             {}

func (f deviceFlow) Wait(ctx context.Context) (*TokenResponse, error) {
	return xaiPollDevice(ctx, f.device)
}
