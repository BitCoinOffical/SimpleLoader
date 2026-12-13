package models

type Formats struct {
	FormatID       *string  `json:"format_id,omitempty"`
	Height         *float64 `json:"height,omitempty"`
	Width          *float64 `json:"width,omitempty"`
	FPS            *float64 `json:"fps,omitempty"`
	Ext            *string  `json:"ext,omitempty"`
	VCodec         *string  `json:"vcodec,omitempty"`
	ACodec         *string  `json:"acodec,omitempty"`
	FileSize       *int64   `json:"filesize,omitempty"`
	FileSizeApprox *int64   `json:"filesize_approx,omitempty"`
	TBR            *float64 `json:"tbr,omitempty"`
	FormatNote     *string  `json:"format_note,omitempty"`
	Resolution     *string  `json:"resolution,omitempty"`
}

type Video struct {
	Title     *string    `json:"title,omitempty"`
	Thumbnail *string    `json:"thumbnail,omitempty"`
	FPS       *float64   `json:"fps,omitempty"`
	FileSize  *int       `json:"file_size,omitempty"`
	Duration  *float64   `json:"duration,omitempty"`
	IsLive    *bool      `json:"is_live,omitempty"`
	Formats   []*Formats `json:"formats,omitempty"`
}
