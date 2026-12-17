package ai

// Image 是与具体上游协议无关的图片输入。
type Image struct {
	MIMEType string
	Data     []byte
}

// Message 单条对话消息；Role 取 system / user / assistant。
type Message struct {
	Role    string  `json:"role"`
	Content string  `json:"content"`
	Images  []Image `json:"-"`
}
