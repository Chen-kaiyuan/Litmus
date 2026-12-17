package figma

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

var (
	fileKeyPattern = regexp.MustCompile(`^[A-Za-z0-9]+$`)
	nodeIDPattern  = regexp.MustCompile(`^[0-9]+:[0-9]+$`)
)

// ParseDesignURL 解析 Figma design 画框或组件链接，并将 node-id 标准化为冒号形式。
func ParseDesignURL(rawURL string) (DesignRef, error) {
	invalid := func(reason string) (DesignRef, error) {
		return DesignRef{}, fmt.Errorf("%w: %s", ErrInvalidDesign, reason)
	}
	parsed, err := url.ParseRequestURI(rawURL)
	if err != nil {
		return invalid("URL 格式非法")
	}
	if parsed.Scheme != "https" {
		return invalid("Figma URL 必须使用 HTTPS")
	}
	host := strings.ToLower(parsed.Host)
	if parsed.User != nil || (host != "figma.com" && host != "www.figma.com") {
		return invalid("Figma URL 主机非法")
	}
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(segments) < 2 || len(segments) > 3 || segments[0] != "design" {
		return invalid("Figma URL 不是 design 链接")
	}
	fileKey := segments[1]
	if !validFileKey(fileKey) {
		return invalid("Figma URL 缺少有效 file key")
	}
	nodeValues, ok := parsed.Query()["node-id"]
	if !ok || len(nodeValues) != 1 {
		return invalid("Figma URL 必须包含且仅包含一个 node-id")
	}
	nodeID := strings.ReplaceAll(nodeValues[0], "-", ":")
	if !validNodeID(nodeID) {
		return invalid("Figma URL 的 node-id 非法")
	}
	return DesignRef{URL: rawURL, FileKey: fileKey, NodeID: nodeID}, nil
}

func validFileKey(fileKey string) bool {
	return fileKeyPattern.MatchString(fileKey)
}

func validNodeID(nodeID string) bool {
	return nodeIDPattern.MatchString(nodeID)
}
