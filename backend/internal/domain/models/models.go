package models

type Formats struct {
	FormatID *string  `json:"format_id,omitempty"`
	Height   *float64 `json:"height,omitempty"`
}

type Video struct {
	Title     *string    `json:"title,omitempty"`
	Thumbnail *string    `json:"thumbnail,omitempty"`
	FPS       *float64   `json:"fps,omitempty"`
	FileSize  *int       `json:"file_size,omitempty"`
	Formats   []*Formats `json:"formats,omitempty"`
}
