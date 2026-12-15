// 附件域：执行域产物，本地磁盘存储（默认 data/attachments/，目录不入库），
// 库内仅记元数据。磁盘文件名 = 生成的附件 ID + 白名单扩展名（防路径穿越），file_name 仅作
// 展示与下载 Content-Disposition。上传要求 executions:write，下载要求 executions:read；
// 挂载到计划项时还需通过项目身份权限，未挂载附件统一按 executions scope 控制。
package service

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// MaxAttachmentSize 附件大小上限（10MB）。
const MaxAttachmentSize = 10 << 20

// MaxAttachmentNameLen 原始文件名长度上限（字符）。
const MaxAttachmentNameLen = 256

// attachmentExts 扩展名白名单 → 按扩展名记录的 MIME（宽松策略：不校验文件内容与
// 客户端声明的 content_type 是否相符，只按白名单扩展名记录，杜绝伪造 MIME 入库）。
var attachmentExts = map[string]string{
	"png":  "image/png",
	"jpg":  "image/jpeg",
	"jpeg": "image/jpeg",
	"webp": "image/webp",
	"gif":  "image/gif",
	"txt":  "text/plain",
	"log":  "text/plain",
	"json": "application/json",
}

// AttachmentService 附件服务。
type AttachmentService struct {
	db   *gorm.DB
	root string // 磁盘存储根目录（相对服务运行目录，默认 data/attachments/）
}

// NewAttachmentService 构造附件服务（root 为磁盘存储根目录）。
func NewAttachmentService(db *gorm.DB, root string) *AttachmentService {
	return &AttachmentService{db: db, root: root}
}

// UploadInput 上传入参（Content 由 handler 从 multipart 文件字段打开）。
type UploadInput struct {
	FileName   string
	Size       int64
	Content    io.Reader
	PlanItemID *int64 // 可选：挂载到的计划项
}

// Upload 上传附件：校验（白名单/大小/挂载项权限）→ 落盘（生成 ID 命名）→ 写元数据行。
// 落盘成功但写库失败时回收磁盘文件，不留孤儿文件；反向（库行在文件缺失）不可能出现。
func (s *AttachmentService) Upload(id *Identity, in UploadInput) (*store.Attachment, error) {
	// 挂载校验：计划项存在且请求者有该项目的 executions:write 身份权限（404/403 语义见 authz.go）
	var projectID int64
	if in.PlanItemID != nil {
		_, plan, err := s.loadItemPlan(*in.PlanItemID)
		if err != nil {
			return nil, err
		}
		projectID = plan.ProjectID
		if err := authorizeProjectResource(s.db, id, projectID, ResExecutions, ScopeWrite); err != nil {
			return nil, err
		}
	} else if !CheckScopeIdentity(id, ResExecutions, ScopeWrite) {
		return nil, ErrForbidden
	}
	ext := attachmentExt(in.FileName)
	if ext == "" {
		return nil, fmt.Errorf("%w: 文件扩展名必须在白名单内（png/jpg/jpeg/webp/gif/txt/log/json）", ErrInvalidArgument)
	}
	if len([]rune(in.FileName)) > MaxAttachmentNameLen {
		return nil, fmt.Errorf("%w: 文件名不能超过 %d 字符", ErrInvalidArgument, MaxAttachmentNameLen)
	}
	if in.Size > MaxAttachmentSize {
		return nil, fmt.Errorf("%w: 附件大小超过上限（%d 字节 > 10MB）", ErrInvalidArgument, in.Size)
	}

	attID := store.NewID()
	att := &store.Attachment{
		ID: attID, PlanItemID: in.PlanItemID, FileName: in.FileName,
		Size: in.Size, ContentType: attachmentExts[ext], UploadedBy: id.UserID,
		StoragePath: filepath.Join(s.root, fmt.Sprintf("%d.%s", attID, ext)),
	}
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return nil, fmt.Errorf("创建附件目录: %w", err)
	}
	if err := writeFile(att.StoragePath, in.Content); err != nil {
		return nil, err
	}
	if err := s.db.Create(att).Error; err != nil {
		_ = os.Remove(att.StoragePath) // 写库失败回收磁盘文件
		return nil, fmt.Errorf("写入附件元数据: %w", err)
	}
	return att, nil
}

// Download 下载附件：加载元数据行 + 鉴权（挂载在计划项上 → 该项目 read 身份门；未挂载 → 登录
// 即可，handler 已做登录校验）+ 打开磁盘文件（调用方负责 Close）。
func (s *AttachmentService) Download(id *Identity, attachmentID int64) (*store.Attachment, *os.File, error) {
	var att store.Attachment
	if err := s.db.First(&att, attachmentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, fmt.Errorf("查询附件: %w", err)
	}
	if att.PlanItemID != nil {
		_, plan, err := s.loadItemPlan(*att.PlanItemID)
		if err != nil {
			return nil, nil, err // 计划项不存在 → 404
		}
		if err := authorizeProjectResource(s.db, id, plan.ProjectID, ResExecutions, ScopeRead); err != nil {
			return nil, nil, err
		}
	} else if !CheckScopeIdentity(id, ResExecutions, ScopeRead) {
		return nil, nil, ErrForbidden
	}
	f, err := os.Open(att.StoragePath)
	if err != nil {
		// 元数据在而文件缺失属于存储层不一致，按内部错误处理（不当作 404 掩盖问题）
		return nil, nil, fmt.Errorf("打开附件文件 %s: %w", att.StoragePath, err)
	}
	return &att, f, nil
}

// ListByPlanItem 按执行项列附件（按上传序；读=所有登录用户，项目不存在 404 不泄露
// 存在性）。item 必须存在且属于路径中的计划（否则 404，与缺陷草稿跨计划隔离语义一致）。
func (s *AttachmentService) ListByPlanItem(id *Identity, planID, itemID int64) ([]store.Attachment, error) {
	item, plan, err := s.loadItemPlan(itemID)
	if err != nil {
		return nil, err
	}
	if item.PlanID != planID {
		return nil, ErrNotFound
	}
	if err := authorizeProjectResource(s.db, id, plan.ProjectID, ResExecutions, ScopeRead); err != nil {
		return nil, err
	}
	atts := make([]store.Attachment, 0)
	if err := s.db.Where("plan_item_id = ?", itemID).Order("id").Find(&atts).Error; err != nil {
		return nil, fmt.Errorf("查询附件列表: %w", err)
	}
	return atts, nil
}

// loadItemPlan 加载计划项与其所属计划（任一不存在 → ErrNotFound）。
func (s *AttachmentService) loadItemPlan(itemID int64) (*store.TestPlanItem, *store.TestPlan, error) {
	var item store.TestPlanItem
	if err := s.db.First(&item, itemID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, fmt.Errorf("查询计划项: %w", err)
	}
	var plan store.TestPlan
	if err := s.db.First(&plan, item.PlanID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, fmt.Errorf("查询计划: %w", err)
	}
	return &item, &plan, nil
}

// attachmentExt 取文件扩展名（小写、去点），返回白名单内的扩展名；空串 = 不在白名单。
func attachmentExt(fileName string) string {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(fileName), "."))
	if _, ok := attachmentExts[ext]; !ok {
		return ""
	}
	return ext
}

// writeFile 把上传内容落盘（原子性由"先落盘后写库+失败回收"保证，见 Upload）。
func writeFile(storagePath string, r io.Reader) error {
	f, err := os.Create(storagePath)
	if err != nil {
		return fmt.Errorf("创建附件文件: %w", err)
	}
	defer f.Close()
	if _, err := io.Copy(f, r); err != nil {
		_ = os.Remove(storagePath)
		return fmt.Errorf("写入附件内容: %w", err)
	}
	return nil
}
