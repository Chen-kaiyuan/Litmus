package service

import "sync"

// Holder 泛型可替换容器（系统集成客户端热重建用，M6）：持有 AI Provider / 飞书客户端 /
// GitLab 客户端等集成组件的当前实例；settings 保存后由 SettingsService 整体替换内容
// （Set），使用方（Generation/Defect/Notify/GitlabSync 各 service）每次使用时 Get，
// 保证配置修改即时生效、无需重启。读多写少场景，RWMutex 足够（无锁竞争热点）。
type Holder[T any] struct {
	mu sync.RWMutex
	v  T
}

// NewHolder 构造容器并注入初始值。
func NewHolder[T any](v T) *Holder[T] {
	return &Holder[T]{v: v}
}

// Get 读取当前值（并发安全）。
func (h *Holder[T]) Get() T {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.v
}

// Set 整体替换当前值（并发安全；旧实例不再被新调用引用，正在进行的调用用完自然释放）。
func (h *Holder[T]) Set(v T) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.v = v
}
