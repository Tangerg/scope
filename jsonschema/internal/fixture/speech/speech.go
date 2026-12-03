// Package speech declares an Output whose name collides with package chat.
package speech

type Output struct {
	MIME  string `json:"mime"`
	Audio []byte `json:"audio"`
}
