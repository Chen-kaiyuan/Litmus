package store

import (
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 应用层 int64 主键生成（雪花样式）：
// 迁移刻意不使用数据库自增（BIGINT PRIMARY KEY 在 SQLite 不自增、两种库的自增语法互不兼容），
// 主键统一由进程内生成：毫秒时间戳 << 22 | 随机节点(10位) << 12 | 毫秒内序号(12位)。
// 时间有序、进程内唯一；跨进程由随机节点位兜底（SQLite 单写者场景本就单进程）。
const (
	idNodeBits = 10
	idSeqBits  = 12

	idNodeMask = (1 << idNodeBits) - 1
	idSeqMask  = (1 << idSeqBits) - 1
)

var (
	idMu   sync.Mutex
	idNode int64
	idLast int64 // 上次发号毫秒（Unix）
	idSeq  int64
)

func init() {
	var b [2]byte
	_, _ = rand.Read(b[:])
	idNode = (int64(b[0]) | int64(b[1])<<8) & idNodeMask
}

// NewID 返回进程内唯一且按时间大致有序的 int64 主键。
func NewID() int64 {
	idMu.Lock()
	defer idMu.Unlock()

	for {
		ms := time.Now().UnixMilli()
		switch {
		case ms > idLast:
			idLast, idSeq = ms, 0
		case ms == idLast:
			if idSeq >= idSeqMask {
				continue // 本毫秒序号耗尽，等待下一毫秒
			}
			idSeq++
		default: // 时钟回拨：沿用旧基准继续递增序号，保证不重复
			idSeq++
		}
		return idLast<<(idNodeBits+idSeqBits) | idNode<<idSeqBits | idSeq
	}
}

// ID JSON 表示为字符串的 int64 主键（雪花 ID 超出 JS Number 安全整数 2^53，
// 前端按数字解析会丢精度，故所有 JSON 响应/请求中的 ID 一律以十进制字符串出现）。
// 模型与库内仍是 int64；API 层模型经 oapi-codegen 的 x-go-type 引用本类型完成字符串化。
type ID int64

// MarshalJSON 序列化为带引号的十进制字符串。
func (i ID) MarshalJSON() ([]byte, error) {
	return []byte(`"` + strconv.FormatInt(int64(i), 10) + `"`), nil
}

// UnmarshalJSON 接受字符串形式（"123"）；同时兼容历史客户端传裸数字。
func (i *ID) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*i = 0
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return fmt.Errorf("ID 必须是十进制整数字符串: %w", err)
	}
	*i = ID(n)
	return nil
}

// String 返回十进制字符串（路径参数拼接用）。
func (i ID) String() string { return strconv.FormatInt(int64(i), 10) }

// ParseID 把路径参数字符串解析为 int64（非法格式返回错误，handler 映射 400）。
func ParseID(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("ID 格式非法: %w", err)
	}
	return n, nil
}
