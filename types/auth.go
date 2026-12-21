package types

type ApiKeyInfoData struct {
	Token string `json:"token"`
}

type ApiKeyInfoResponse struct {
	Status int            `json:"status"`
	Data   ApiKeyInfoData `json:"data"`
}
