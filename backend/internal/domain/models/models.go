package models

type Formats struct {
	FormatID *string  `json:"format_id"`
	Height   *float64 `json:"height"`
}

type Video struct {
	Title     *string    `json:"title"`
	Thumbnail *string    `json:"thumbnail"`
	FPS       *float64   `json:"fps"`
	FileSize  *int       `json:"file_size"`
	Formats   []*Formats `json:"formats"`
}
