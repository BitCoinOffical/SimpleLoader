package dto

type VideoURL struct {
	URL string `json:"url" binding:"required,video_url"`
}
