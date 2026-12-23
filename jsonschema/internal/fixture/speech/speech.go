package speech

type Output struct {
	MIME  string `json:"mime"`
	Audio []byte `json:"audio"`
}
