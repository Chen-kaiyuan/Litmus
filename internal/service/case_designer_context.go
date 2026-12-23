package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/figma"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type CaseDesignerContextProvider struct {
	db        *gorm.DB
	feishu    *Holder[FeishuFetcher]
	figma     *Holder[figma.DesignFetcher]
	knowledge *KnowledgeService
}

func NewCaseDesignerContextProvider(db *gorm.DB, feishu *Holder[FeishuFetcher], design *Holder[figma.DesignFetcher], knowledge *KnowledgeService) *CaseDesignerContextProvider {
	return &CaseDesignerContextProvider{db: db, feishu: feishu, figma: design, knowledge: knowledge}
}

func (p *CaseDesignerContextProvider) Snapshot(ctx context.Context, actor *Identity, in CreateAgentSessionInput) (json.RawMessage, []SessionFileInput, error) {
	var prd any
	switch PRDSource(in.PRDSource) {
	case PRDSourceNone, "":
		prd = nil
	case PRDSourceText, PRDSourceUpload:
		prd = map[string]any{"source": in.PRDSource, "ref": in.PRDRef, "content": in.PRDContent}
	case PRDSourceFeishu:
		if p.feishu == nil || p.feishu.Get() == nil {
			return nil, nil, fmt.Errorf("%w: 未配置飞书文档读取", ErrInvalidArgument)
		}
		content, err := p.feishu.Get()(ctx, in.PRDRef)
		if err != nil {
			return nil, nil, err
		}
		prd = map[string]any{"source": in.PRDSource, "ref": in.PRDRef, "content": content}
	case "url":
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, in.PRDRef, nil)
		if err != nil {
			return nil, nil, err
		}
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, nil, err
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return nil, nil, fmt.Errorf("%w: PRD URL 返回 %d", ErrInvalidArgument, response.StatusCode)
		}
		content, err := io.ReadAll(io.LimitReader(response.Body, maxPRDContent+1))
		if err != nil {
			return nil, nil, err
		}
		if len(content) > maxPRDContent {
			return nil, nil, fmt.Errorf("%w: PRD 内容超过限制", ErrInvalidArgument)
		}
		prd = map[string]any{"source": in.PRDSource, "ref": in.PRDRef, "content": string(content)}
	default:
		return nil, nil, fmt.Errorf("%w: 不支持的 PRD 来源", ErrInvalidArgument)
	}
	var design any
	var files []SessionFileInput
	if strings.TrimSpace(in.DesignRef) != "" {
		if p.figma == nil || p.figma.Get() == nil {
			return nil, nil, fmt.Errorf("%w: 未配置 Figma 设计读取", ErrInvalidArgument)
		}
		ref, err := figma.ParseDesignURL(in.DesignRef)
		if err != nil {
			return nil, nil, err
		}
		snapshot, err := p.figma.Get().FetchSnapshot(ctx, ref)
		if err != nil {
			return nil, nil, err
		}
		digest := sha256.Sum256(snapshot.Screenshot)
		design = map[string]any{
			"ref": in.DesignRef, "content": snapshot.Content,
			"screenshot_mime": snapshot.ScreenshotMIME, "screenshot_sha256": hex.EncodeToString(digest[:]),
		}
		extension := ".png"
		if snapshot.ScreenshotMIME == "image/jpeg" {
			extension = ".jpg"
		} else if snapshot.ScreenshotMIME == "image/webp" {
			extension = ".webp"
		}
		files = append(files, SessionFileInput{FileName: "context-figma" + extension, Size: int64(len(snapshot.Screenshot)), Content: bytes.NewReader(snapshot.Screenshot)})
	}
	encoded, err := json.Marshal(map[string]any{"prd": prd, "figma": design})
	if err != nil {
		return nil, nil, err
	}
	return encoded, files, nil
}

func (p *CaseDesignerContextProvider) SearchKnowledge(ctx context.Context, actor *Identity, projectID int64, query, typ string) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := authorizeProjectResource(p.db, actor, projectID, ResKnowledge, ScopeRead); err != nil {
		return nil, err
	}
	hits, err := p.knowledge.Search(actor, projectID, query, typ)
	if err != nil {
		return nil, err
	}
	if hits == nil {
		hits = []SearchHit{}
	}
	return json.Marshal(map[string]any{"items": hits})
}

type caseDesignerSessionContext struct {
	PRD   json.RawMessage `json:"prd"`
	Figma json.RawMessage `json:"figma"`
}

func (s *CaseDesignerService) resolvePrincipal(ctx context.Context, raw string) (*Identity, error) {
	var ref PrincipalRef
	if err := json.Unmarshal([]byte(raw), &ref); err != nil {
		return nil, fmt.Errorf("%w: 解析持久 PrincipalRef: %v", ErrUnauthenticated, err)
	}
	return s.identities.Resolve(ctx, ref)
}

func (s *CaseDesignerService) EnsureContextSnapshot(ctx context.Context, sessionID int64, fencing int64) error {
	var run store.AgentRun
	if err := s.db.Where("session_id = ? AND fencing_token = ?", sessionID, fencing).Take(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return fmt.Errorf("查询上下文 Run: %w", err)
	}
	var session store.AgentSession
	if err := s.db.First(&session, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return fmt.Errorf("查询上下文 Session: %w", err)
	}
	actor, err := s.resolvePrincipal(ctx, run.PrincipalJSON)
	if err != nil {
		return err
	}
	if err := authorizeProjectResource(s.db, actor, session.ProjectID, ResCases, ScopeWrite); err != nil {
		return err
	}
	if session.ContextSHA256 != "" {
		return nil
	}
	var persisted agentSessionInputSnapshot
	if err := json.Unmarshal([]byte(session.InputJSON), &persisted); err != nil {
		return fmt.Errorf("解析 Session 上下文输入: %w", err)
	}
	input := CreateAgentSessionInput{PRDSource: persisted.PRDSource, PRDRef: persisted.PRDRef, PRDContent: persisted.PRDContent, DesignRef: persisted.DesignRef}
	if s.context == nil {
		return fmt.Errorf("%w: 未配置 Case Designer 上下文提供器", ErrInvalidArgument)
	}
	// 外部 PRD/Figma 读取严格发生在数据库事务之外。
	snapshot, files, err := s.context.Snapshot(ctx, actor, input)
	if err != nil {
		return err
	}
	if !json.Valid(snapshot) {
		return fmt.Errorf("%w: 上下文快照不是合法 JSON", ErrInvalidArgument)
	}
	digest := sha256.Sum256(snapshot)
	contextSHA := hex.EncodeToString(digest[:])
	var committed []*store.AgentEvent
	err = s.transaction(func(tx *gorm.DB) error {
		committed = nil
		lockedSession, err := lockAgentRunSession(tx, sessionID)
		if err != nil {
			return err
		}
		lockedRun, err := lockAgentRun(tx, run.ID)
		if err != nil {
			return err
		}
		if lockedRun.SessionID != sessionID || lockedRun.FencingToken != fencing || lockedRun.Status != "running" ||
			lockedRun.LeaseExpiresAt == nil || !lockedRun.LeaseExpiresAt.After(time.Now()) {
			return fmt.Errorf("%w: 上下文固化要求运行中且租约有效的 Run", ErrConflict)
		}
		if lockedSession.ContextSHA256 != "" {
			return nil
		}
		if !run.DryRun {
			for _, file := range files {
				runID := run.ID
				file.RunID = &runID
				_, fileEvent, err := s.files.save(tx, actor, sessionID, file, "context")
				if err != nil {
					return err
				}
				committed = append(committed, fileEvent)
			}
		}
		result := tx.Model(&store.AgentSession{}).
			Where("id = ? AND (context_sha256 = '' OR context_sha256 IS NULL)", sessionID).
			Updates(map[string]any{"context_snapshot_json": string(snapshot), "context_sha256": contextSHA, "updated_at": time.Now()})
		if result.Error != nil {
			return fmt.Errorf("保存上下文快照: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("%w: 上下文快照已固化", ErrConflict)
		}
		event, err := s.events.Append(tx, AppendEventInput{
			SessionID: sessionID, RunID: &run.ID, Type: "session.context_ready",
			Payload: map[string]any{"context_sha256": contextSHA},
		})
		if err != nil {
			return err
		}
		committed = append(committed, event)
		return nil
	})
	if err != nil {
		return err
	}
	for _, event := range committed {
		s.events.PublishCommitted(event)
	}
	return nil
}

func (s *CaseDesignerService) readContext(ctx context.Context, actor *Identity, sessionID int64) (*store.AgentSession, caseDesignerSessionContext, error) {
	var session store.AgentSession
	if err := s.db.First(&session, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, caseDesignerSessionContext{}, ErrNotFound
		}
		return nil, caseDesignerSessionContext{}, fmt.Errorf("查询快照 Session: %w", err)
	}
	if err := authorizeProjectResource(s.db, actor, session.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, caseDesignerSessionContext{}, err
	}
	if session.ContextSHA256 == "" {
		return nil, caseDesignerSessionContext{}, fmt.Errorf("%w: 上下文快照尚未固化", ErrConflict)
	}
	var snapshot caseDesignerSessionContext
	if err := json.Unmarshal([]byte(session.ContextSnapshotJSON), &snapshot); err != nil {
		return nil, caseDesignerSessionContext{}, fmt.Errorf("解析持久上下文快照: %w", err)
	}
	return &session, snapshot, nil
}

func (s *CaseDesignerService) ReadPRD(ctx context.Context, actor *Identity, sessionID int64) (any, error) {
	_, snapshot, err := s.readContext(ctx, actor, sessionID)
	if err != nil {
		return nil, err
	}
	if len(snapshot.PRD) == 0 || string(snapshot.PRD) == "null" {
		return nil, fmt.Errorf("%w: 当前 Session 没有 PRD 快照", ErrNotFound)
	}
	var value any
	if err := json.Unmarshal(snapshot.PRD, &value); err != nil {
		return nil, err
	}
	return value, nil
}

func (s *CaseDesignerService) ReadFigmaContext(ctx context.Context, actor *Identity, sessionID int64) (any, error) {
	_, snapshot, err := s.readContext(ctx, actor, sessionID)
	if err != nil {
		return nil, err
	}
	if len(snapshot.Figma) == 0 || string(snapshot.Figma) == "null" {
		return nil, fmt.Errorf("%w: 当前 Session 没有 Figma 快照", ErrNotFound)
	}
	var value any
	if err := json.Unmarshal(snapshot.Figma, &value); err != nil {
		return nil, err
	}
	return value, nil
}

func (s *CaseDesignerService) SearchKnowledge(ctx context.Context, actor *Identity, sessionID, _ int64, query, typ string) (json.RawMessage, error) {
	if s.context == nil {
		return nil, fmt.Errorf("%w: 未配置知识库检索", ErrInvalidArgument)
	}
	var session store.AgentSession
	if err := s.db.First(&session, sessionID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return s.context.SearchKnowledge(ctx, actor, session.ProjectID, query, typ)
}

func (s *CaseDesignerService) CleanupOrphanedFiles() error {
	if s.files == nil || s.files.root == "" {
		return fmt.Errorf("%w: Session 文件目录未配置", ErrInvalidArgument)
	}
	root, err := os.OpenRoot(s.files.root)
	if err != nil {
		return err
	}
	defer root.Close()
	return filepath.WalkDir(s.files.root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		relative, err := filepath.Rel(s.files.root, path)
		if err != nil {
			return err
		}
		storagePath := filepath.ToSlash(relative)
		var count int64
		if err := s.db.Model(&store.AgentSessionFile{}).Where("storage_path = ?", storagePath).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			if err := root.Remove(storagePath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	})
}
