package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

const (
	maxSessionFileSize         int64 = MaxAttachmentSize
	maxSessionFileNameLen            = 255
	sessionFileNameRandomBytes       = 16
)

type SessionFileInput struct {
	FileName string
	Size     int64
	Content  io.Reader
	RunID    *int64
	DryRun   bool
}

type SessionFileService struct {
	db     *gorm.DB
	root   string
	events *AgentEventService
}

func NewSessionFileService(db *gorm.DB, root string, eventServices ...*AgentEventService) *SessionFileService {
	events := NewAgentEventService(db)
	if len(eventServices) > 0 && eventServices[0] != nil {
		events = eventServices[0]
	}
	return &SessionFileService{db: db, root: root, events: events}
}

func (s *SessionFileService) eventService() *AgentEventService {
	if s.events == nil {
		s.events = NewAgentEventService(s.db)
	}
	return s.events
}

type sessionFilePendingPath struct {
	root        string
	storagePath string
}

type sessionFileSavePoint struct {
	name        string
	pendingFrom int
}

type sessionFileTxConn struct {
	gorm.ConnPool
	committer gorm.TxCommitter
	tx        gorm.Tx
	dialect   string

	mu                 sync.Mutex
	pending            []sessionFilePendingPath
	savepoints         []sessionFileSavePoint
	deferredCleanupErr error
	finished           bool
}

func newSessionFileTxConn(pool gorm.ConnPool, committer gorm.TxCommitter, dialect string) *sessionFileTxConn {
	conn := &sessionFileTxConn{ConnPool: pool, committer: committer, dialect: dialect}
	conn.tx, _ = pool.(gorm.Tx)
	return conn
}

// sessionFilePreparedStmtTxConn 在 PreparedStmtTX 外观察事务控制语句。
// PreparedStmtTX 自身会直接 prepare 后经内部 Tx.StmtContext 执行，绕过 ConnPool.ExecContext。
type sessionFilePreparedStmtTxConn struct {
	*gorm.PreparedStmtTX
	tracker *sessionFileTxConn
}

func (c *sessionFilePreparedStmtTxConn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	_, _, ok := parseSessionFileSavePointOperation(query, c.tracker.dialect)
	if !ok || len(args) > 0 {
		return c.PreparedStmtTX.ExecContext(ctx, query, args...)
	}
	return c.tracker.ExecContext(ctx, query, args...)
}

func (c *sessionFilePreparedStmtTxConn) Commit() error {
	return c.tracker.Commit()
}

func (c *sessionFilePreparedStmtTxConn) Rollback() error {
	return c.tracker.Rollback()
}

func (c *sessionFilePreparedStmtTxConn) StmtContext(ctx context.Context, stmt *sql.Stmt) *sql.Stmt {
	return c.tracker.StmtContext(ctx, stmt)
}

func wrapSessionFilePreparedStmtTx(prepared *gorm.PreparedStmtTX, tracker *sessionFileTxConn) *sessionFilePreparedStmtTxConn {
	prepared.Tx = tracker
	return &sessionFilePreparedStmtTxConn{PreparedStmtTX: prepared, tracker: tracker}
}

func trackSessionFileTransaction(tx *gorm.DB) (*sessionFileTxConn, error) {
	if tx == nil || tx.Statement == nil {
		return nil, gorm.ErrInvalidTransaction
	}
	dialect := ""
	if tx.Dialector != nil {
		dialect = tx.Dialector.Name()
	}
	switch pool := tx.Statement.ConnPool.(type) {
	case *sessionFileTxConn:
		return pool, nil
	case *sessionFilePreparedStmtTxConn:
		return pool.tracker, nil
	case *gorm.PreparedStmtTX:
		if pool == nil || pool.Tx == nil {
			return nil, gorm.ErrInvalidTransaction
		}
		// GORM 再次 Session(PrepareStmt:true) 可能包住已有 wrapper；还原到它，避免双 tracker。
		if existing, ok := pool.Tx.(*sessionFilePreparedStmtTxConn); ok {
			tx.Statement.ConnPool = existing
			return existing.tracker, nil
		}
		conn, ok := pool.Tx.(*sessionFileTxConn)
		if !ok {
			conn = newSessionFileTxConn(pool.Tx, pool.Tx, dialect)
		}
		tx.Statement.ConnPool = wrapSessionFilePreparedStmtTx(pool, conn)
		return conn, nil
	default:
		committer, ok := pool.(gorm.TxCommitter)
		if !ok || committer == nil {
			return nil, gorm.ErrInvalidTransaction
		}
		conn := newSessionFileTxConn(pool, committer, dialect)
		tx.Statement.ConnPool = conn
		return conn, nil
	}
}

func (c *sessionFileTxConn) track(file sessionFilePendingPath) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finished {
		return sql.ErrTxDone
	}
	c.pending = append(c.pending, file)
	return nil
}

func cleanupSessionFilePendingPaths(paths []sessionFilePendingPath) ([]sessionFilePendingPath, error) {
	var failed []sessionFilePendingPath
	var errs []error
	for _, path := range paths {
		root, err := os.OpenRoot(path.root)
		if err != nil {
			failed = append(failed, path)
			errs = append(errs, fmt.Errorf("打开待回收 Session 文件根目录: %w", err))
			continue
		}
		removeErr := root.Remove(path.storagePath)
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			failed = append(failed, path)
			errs = append(errs, fmt.Errorf("回收未提交 Session 文件: %w", removeErr))
		}
		if closeErr := root.Close(); closeErr != nil {
			errs = append(errs, fmt.Errorf("关闭待回收 Session 文件根目录: %w", closeErr))
		}
	}
	return failed, errors.Join(errs...)
}

// finishLocked 只在首个真实事务终结调用中处理文件，避免后续 ErrTxDone 误删已提交文件。
func (c *sessionFileTxConn) finishLocked(committed bool, transactionErr error) error {
	if c.finished {
		return transactionErr
	}
	c.finished = true
	c.savepoints = nil
	if committed {
		c.pending = nil
		c.deferredCleanupErr = nil
		return transactionErr
	}
	failed, cleanupErr := cleanupSessionFilePendingPaths(c.pending)
	c.pending = failed
	return errors.Join(transactionErr, c.deferredCleanupErr, cleanupErr)
}

func (c *sessionFileTxConn) Commit() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.finished && c.deferredCleanupErr != nil {
		return fmt.Errorf("Session 文件 SavePoint 回收失败，事务必须回滚: %w", c.deferredCleanupErr)
	}
	err := c.committer.Commit()
	return c.finishLocked(err == nil, err)
}

func (c *sessionFileTxConn) Rollback() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.committer.Rollback()
	return c.finishLocked(false, err)
}

type sessionFileSavePointOperationKind uint8

const (
	sessionFileSavePointCreate sessionFileSavePointOperationKind = iota + 1
	sessionFileSavePointRollback
	sessionFileSavePointRelease
)

type sessionFileSQLToken struct {
	text   string
	quoted bool
}

func sessionFileSQLSpace(char byte) bool {
	switch char {
	case ' ', '\t', '\n', '\r', '\f', '\v':
		return true
	default:
		return false
	}
}

// lexSessionFileSQL 只解析 SavePoint 语句需要的 token，不执行或改写 SQL。
// 支持 SQLite/Postgres 双引号及 SQLite 的其他引号形式，并保留 quoted 语义。
func lexSessionFileSQL(query string) ([]sessionFileSQLToken, bool) {
	var tokens []sessionFileSQLToken
	for i := 0; i < len(query); {
		for i < len(query) && sessionFileSQLSpace(query[i]) {
			i++
		}
		if i == len(query) {
			break
		}
		if query[i] == ';' {
			i++
			for i < len(query) && sessionFileSQLSpace(query[i]) {
				i++
			}
			if i != len(query) {
				return nil, false
			}
			break
		}
		if strings.ContainsRune("\"'`[", rune(query[i])) {
			open := query[i]
			close := open
			if open == '[' {
				close = ']'
			}
			i++
			var name strings.Builder
			closed := false
			for i < len(query) {
				if query[i] != close {
					name.WriteByte(query[i])
					i++
					continue
				}
				if open != '[' && i+1 < len(query) && query[i+1] == close {
					name.WriteByte(close)
					i += 2
					continue
				}
				i++
				closed = true
				break
			}
			if !closed || i < len(query) && !sessionFileSQLSpace(query[i]) && query[i] != ';' {
				return nil, false
			}
			tokens = append(tokens, sessionFileSQLToken{text: name.String(), quoted: true})
			continue
		}
		start := i
		for i < len(query) && !sessionFileSQLSpace(query[i]) && query[i] != ';' {
			if strings.ContainsRune("\"'`[]", rune(query[i])) {
				return nil, false
			}
			i++
		}
		tokens = append(tokens, sessionFileSQLToken{text: query[start:i]})
	}
	return tokens, true
}

func sessionFileSQLKeyword(token sessionFileSQLToken, keyword string) bool {
	return !token.quoted && strings.EqualFold(token.text, keyword)
}

func sessionFileCanonicalSavePointName(name string, quoted bool, dialect string) string {
	if quoted && dialect != "sqlite" {
		return name
	}
	// SQLite sqlite3StrICmp 与未加引号标识符至少按 ASCII 大小写不敏感匹配。
	bytes := []byte(name)
	for i, char := range bytes {
		if char >= 'A' && char <= 'Z' {
			bytes[i] = char + ('a' - 'A')
		}
	}
	return string(bytes)
}

func parseSessionFileSavePointOperation(query, dialect string) (string, sessionFileSavePointOperationKind, bool) {
	tokens, ok := lexSessionFileSQL(query)
	if !ok || len(tokens) == 0 {
		return "", 0, false
	}
	kind := sessionFileSavePointCreate
	index := 1
	switch {
	case sessionFileSQLKeyword(tokens[0], "SAVEPOINT") && len(tokens) == 2:
	case sessionFileSQLKeyword(tokens[0], "RELEASE") && (len(tokens) == 2 || len(tokens) == 3):
		kind = sessionFileSavePointRelease
		if len(tokens) == 2 && sessionFileSQLKeyword(tokens[1], "SAVEPOINT") {
			return "", 0, false
		}
		if len(tokens) == 3 {
			if !sessionFileSQLKeyword(tokens[1], "SAVEPOINT") {
				return "", 0, false
			}
			index = 2
		}
	case sessionFileSQLKeyword(tokens[0], "ROLLBACK"):
		kind = sessionFileSavePointRollback
		if index < len(tokens) && (sessionFileSQLKeyword(tokens[index], "WORK") || sessionFileSQLKeyword(tokens[index], "TRANSACTION")) {
			index++
		}
		if index >= len(tokens) || !sessionFileSQLKeyword(tokens[index], "TO") {
			return "", 0, false
		}
		index++
		if index < len(tokens) && sessionFileSQLKeyword(tokens[index], "SAVEPOINT") {
			index++
		}
		if index != len(tokens)-1 {
			return "", 0, false
		}
	default:
		return "", 0, false
	}
	name := tokens[index]
	return sessionFileCanonicalSavePointName(name.text, name.quoted, dialect), kind, true
}

func (c *sessionFileTxConn) findSavePointLocked(name string) int {
	for i := len(c.savepoints) - 1; i >= 0; i-- {
		if c.savepoints[i].name == name {
			return i
		}
	}
	return -1
}

func (c *sessionFileTxConn) rollbackToSavePointLocked(name string) error {
	boundary := 0
	marker := c.findSavePointLocked(name)
	if marker >= 0 {
		boundary = c.savepoints[marker].pendingFrom
	}
	failed, cleanupErr := cleanupSessionFilePendingPaths(c.pending[boundary:])
	retained := append([]sessionFilePendingPath(nil), c.pending[:boundary]...)
	c.pending = append(retained, failed...)
	if marker >= 0 {
		// ROLLBACK TO 保留目标 SavePoint，但销毁其后创建的 SavePoint。
		c.savepoints = c.savepoints[:marker+1]
	} else {
		// 仅在底层 ROLLBACK 成功后才会到这里：名称虽早于 tracker，但已由数据库确认存在。
		// SQL 失败会在 ExecContext 直接返回，不允许把未知名称当作有效边界清理文件。
		c.savepoints = []sessionFileSavePoint{{name: name}}
	}
	if len(failed) > 0 {
		c.deferredCleanupErr = errors.Join(c.deferredCleanupErr, cleanupErr)
	}
	return cleanupErr
}

func (c *sessionFileTxConn) releaseSavePointLocked(name string) {
	marker := c.findSavePointLocked(name)
	if marker >= 0 {
		// RELEASE 删除最近同名及其后标记，但绝不回滚或回收文件。
		c.savepoints = c.savepoints[:marker]
	} else {
		// 底层 RELEASE 已成功，未跟踪名称只能早于 tracker，其后所有已知标记也一并释放。
		c.savepoints = nil
	}
}

// ExecContext 跟踪 GORM SQLite/Postgres Dialector 发出的 SavePoint SQL。
// ConnPool 由整个事务共享，因此外层 Session 的 RollbackTo 也不会绕过 tracker。
func (c *sessionFileTxConn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	name, kind, ok := parseSessionFileSavePointOperation(query, c.dialect)
	if !ok || len(args) > 0 {
		return c.ConnPool.ExecContext(ctx, query, args...)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	result, err := c.ConnPool.ExecContext(ctx, query, args...)
	if err != nil {
		return result, err
	}
	switch kind {
	case sessionFileSavePointRollback:
		err = c.rollbackToSavePointLocked(name)
	case sessionFileSavePointRelease:
		c.releaseSavePointLocked(name)
	default:
		c.savepoints = append(c.savepoints, sessionFileSavePoint{name: name, pendingFrom: len(c.pending)})
	}
	return result, err
}

func (c *sessionFileTxConn) StmtContext(ctx context.Context, stmt *sql.Stmt) *sql.Stmt {
	if c.tx != nil {
		return c.tx.StmtContext(ctx, stmt)
	}
	return stmt
}

func validateSessionFileInput(in SessionFileInput) (string, error) {
	name := in.FileName
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") ||
		filepath.IsAbs(name) || filepath.Base(name) != name {
		return "", fmt.Errorf("%w: 原始文件名包含路径或父目录片段", ErrInvalidArgument)
	}
	if len([]rune(name)) > maxSessionFileNameLen {
		return "", fmt.Errorf("%w: 文件名不能超过 %d 字符", ErrInvalidArgument, maxSessionFileNameLen)
	}
	ext := attachmentExt(name)
	if ext == "" {
		return "", fmt.Errorf("%w: 文件扩展名必须在白名单内（png/jpg/jpeg/webp/gif/txt/log/json）", ErrInvalidArgument)
	}
	if in.Size < 0 || in.Size > maxSessionFileSize {
		return "", fmt.Errorf("%w: 文件大小必须在 0–%d 字节之间", ErrInvalidArgument, maxSessionFileSize)
	}
	if in.Content == nil {
		return "", fmt.Errorf("%w: 文件内容不能为空", ErrInvalidArgument)
	}
	return ext, nil
}

func validateSessionFileRun(tx *gorm.DB, sessionID int64, runID *int64) (*store.AgentRun, error) {
	if runID == nil {
		return nil, nil
	}
	if *runID <= 0 {
		return nil, fmt.Errorf("%w: run_id 非法", ErrInvalidArgument)
	}
	var run store.AgentRun
	err := tx.Where("id = ? AND session_id = ?", *runID, sessionID).Take(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询 Session 文件 Run: %w", err)
	}
	return &run, nil
}

func (s *SessionFileService) openSessionFileRoot(sessionID int64) (*os.Root, string, error) {
	if s.root == "" {
		return nil, "", fmt.Errorf("Session 文件存储根目录未配置")
	}
	if err := os.MkdirAll(s.root, 0o700); err != nil {
		return nil, "", fmt.Errorf("创建 Session 文件根目录: %w", err)
	}
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, "", fmt.Errorf("打开 Session 文件根目录: %w", err)
	}
	closeWithError := func(err error) (*os.Root, string, error) {
		_ = root.Close()
		return nil, "", err
	}
	if err := root.Chmod(".", 0o700); err != nil {
		return closeWithError(fmt.Errorf("收紧 Session 文件根目录权限: %w", err))
	}
	dir := strconv.FormatInt(sessionID, 10)
	if err := root.MkdirAll(dir, 0o700); err != nil {
		return closeWithError(fmt.Errorf("创建 Session 文件目录: %w", err))
	}
	if err := root.Chmod(dir, 0o700); err != nil {
		return closeWithError(fmt.Errorf("收紧 Session 文件目录权限: %w", err))
	}
	return root, dir, nil
}

func createSessionFile(root *os.Root, dir, ext string) (*os.File, string, error) {
	for range 16 {
		var random [sessionFileNameRandomBytes]byte
		if _, err := rand.Read(random[:]); err != nil {
			return nil, "", fmt.Errorf("生成 Session 文件磁盘名: %w", err)
		}
		storagePath := filepath.Join(dir, hex.EncodeToString(random[:])+"."+ext)
		file, err := root.OpenFile(storagePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return file, storagePath, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, "", fmt.Errorf("创建 Session 文件: %w", err)
		}
	}
	return nil, "", fmt.Errorf("生成唯一 Session 文件磁盘名冲突")
}

func writeSessionFileContent(file *os.File, content io.Reader) (int64, string, []byte, error) {
	limited := &io.LimitedReader{R: content, N: maxSessionFileSize + 1}
	hash := sha256.New()
	prefix := make([]byte, 0, 512)
	buffer := make([]byte, 32*1024)
	var size int64
	for {
		n, readErr := limited.Read(buffer)
		if n > 0 {
			chunk := buffer[:n]
			if len(prefix) < 512 {
				remaining := 512 - len(prefix)
				if len(chunk) < remaining {
					remaining = len(chunk)
				}
				prefix = append(prefix, chunk[:remaining]...)
			}
			written, err := file.Write(chunk)
			if err != nil {
				return 0, "", nil, fmt.Errorf("写入 Session 文件内容: %w", err)
			}
			if written != len(chunk) {
				return 0, "", nil, fmt.Errorf("写入 Session 文件内容: %w", io.ErrShortWrite)
			}
			_, _ = hash.Write(chunk)
			size += int64(n)
			if size > maxSessionFileSize {
				return 0, "", nil, fmt.Errorf("%w: 文件实际大小超过 10MiB", ErrInvalidArgument)
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return 0, "", nil, fmt.Errorf("读取 Session 文件内容: %w", readErr)
		}
	}
	return size, hex.EncodeToString(hash.Sum(nil)), prefix, nil
}

func validSessionFileJSON(root *os.Root, storagePath string) error {
	file, err := root.Open(storagePath)
	if err != nil {
		return fmt.Errorf("打开 JSON Session 文件校验内容: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return fmt.Errorf("%w: JSON 文件内容非法", ErrInvalidArgument)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: JSON 文件不得包含尾随数据", ErrInvalidArgument)
	}
	return nil
}

func sessionFileContentType(root *os.Root, storagePath, ext string, prefix []byte) (string, error) {
	expected := attachmentExts[ext]
	detected, _, err := mime.ParseMediaType(http.DetectContentType(prefix))
	if err != nil {
		return "", fmt.Errorf("识别 Session 文件 MIME: %w", err)
	}
	if ext == "json" {
		if detected != "text/plain" {
			return "", fmt.Errorf("%w: JSON 文件实际 MIME 为 %s", ErrInvalidArgument, detected)
		}
		if err := validSessionFileJSON(root, storagePath); err != nil {
			return "", err
		}
		return expected, nil
	}
	if detected != expected {
		return "", fmt.Errorf("%w: 文件扩展名与实际 MIME 不符（%s != %s）", ErrInvalidArgument, detected, expected)
	}
	return expected, nil
}

func findSessionFileArtifact(tx *gorm.DB, runID int64, sha256 string) (*store.AgentSessionFile, error) {
	var file store.AgentSessionFile
	err := tx.Where("run_id = ? AND kind = ? AND sha256 = ?", runID, "artifact", sha256).Take(&file).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("查询幂等 Session 产物: %w", err)
	}
	return &file, nil
}

func (s *SessionFileService) save(tx *gorm.DB, actor *Identity, sessionID int64, in SessionFileInput, kind string) (
	result *store.AgentSessionFile, committed *store.AgentEvent, err error,
) {
	ext, err := validateSessionFileInput(in)
	if err != nil {
		return nil, nil, err
	}
	if sessionID <= 0 {
		return nil, nil, fmt.Errorf("%w: session_id 非法", ErrInvalidArgument)
	}
	if err := authorizeAgentWrite(actor); err != nil {
		return nil, nil, err
	}
	if (kind == "artifact" || kind == "context") && in.RunID == nil {
		return nil, nil, fmt.Errorf("%w: %s 文件必须绑定 run_id", ErrInvalidArgument, kind)
	}
	if kind == "artifact" && in.DryRun {
		return nil, nil, fmt.Errorf("%w: dry-run 不得创建产物", ErrInvalidArgument)
	}
	session, err := lockAgentRunSession(tx, sessionID)
	if err != nil {
		return nil, nil, err
	}
	if err := authorizeProjectResource(tx, actor, session.ProjectID, ResCases, ScopeWrite); err != nil {
		return nil, nil, err
	}
	run, err := validateSessionFileRun(tx, sessionID, in.RunID)
	if err != nil {
		return nil, nil, err
	}
	if kind == "artifact" && run != nil && run.DryRun {
		return nil, nil, fmt.Errorf("%w: dry-run Run 不得创建产物", ErrConflict)
	}

	root, dir, err := s.openSessionFileRoot(sessionID)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	file, storagePath, err := createSessionFile(root, dir, ext)
	if err != nil {
		return nil, nil, err
	}
	tracked := false
	defer func() {
		if tracked {
			return
		}
		if removeErr := root.Remove(storagePath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("回收 Session 文件: %w", removeErr))
			result = nil
			committed = nil
		}
	}()

	actualSize, digest, prefix, err := writeSessionFileContent(file, in.Content)
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	if err := file.Close(); err != nil {
		return nil, nil, fmt.Errorf("关闭 Session 文件: %w", err)
	}
	if actualSize != in.Size {
		return nil, nil, fmt.Errorf("%w: 文件声明大小 %d 与实际大小 %d 不一致", ErrInvalidArgument, in.Size, actualSize)
	}
	contentType, err := sessionFileContentType(root, storagePath, ext, prefix)
	if err != nil {
		return nil, nil, err
	}
	if kind == "artifact" {
		existing, err := findSessionFileArtifact(tx, *in.RunID, digest)
		if err != nil {
			return nil, nil, err
		}
		if existing != nil {
			return existing, nil, nil
		}
	}

	metadata := &store.AgentSessionFile{
		ID: store.NewID(), SessionID: sessionID, RunID: in.RunID, Kind: kind, FileName: in.FileName,
		Size: actualSize, ContentType: contentType, SHA256: digest, StoragePath: storagePath,
		UploadedBy: actor.UserID, CreatedAt: time.Now(),
	}
	write := tx
	if kind == "artifact" {
		write = write.Clauses(clause.OnConflict{DoNothing: true})
	}
	created := write.Create(metadata)
	if created.Error != nil {
		return nil, nil, fmt.Errorf("写入 Session 文件元数据: %w", created.Error)
	}
	if kind == "artifact" && created.RowsAffected == 0 {
		existing, err := findSessionFileArtifact(tx, *in.RunID, digest)
		if err != nil {
			return nil, nil, err
		}
		if existing == nil {
			return nil, nil, fmt.Errorf("%w: Session 产物幂等冲突", ErrConflict)
		}
		return existing, nil, nil
	}
	event, err := s.eventService().Append(tx, AppendEventInput{
		SessionID: sessionID, RunID: in.RunID, Type: "session.file_added",
		Payload: map[string]any{
			"file_id": metadata.ID, "kind": metadata.Kind, "file_name": metadata.FileName,
			"size": metadata.Size, "content_type": metadata.ContentType, "sha256": metadata.SHA256,
			"created_by": metadata.UploadedBy,
		},
	})
	if err != nil {
		return nil, nil, err
	}
	transaction, err := trackSessionFileTransaction(tx)
	if err != nil {
		return nil, nil, fmt.Errorf("绑定 Session 文件事务生命周期: %w", err)
	}
	if err := transaction.track(sessionFilePendingPath{root: s.root, storagePath: storagePath}); err != nil {
		return nil, nil, fmt.Errorf("登记未提交 Session 文件: %w", err)
	}
	tracked = true
	return metadata, event, nil
}

func (s *SessionFileService) saveWithCommittedEvent(
	save func(*gorm.DB) (*store.AgentSessionFile, *store.AgentEvent, error),
) (*store.AgentSessionFile, error) {
	var file *store.AgentSessionFile
	var committed *store.AgentEvent
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		file, committed, err = save(tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.eventService().PublishCommitted(committed)
	return file, nil
}

func (s *SessionFileService) SaveUpload(actor *Identity, sessionID int64, in SessionFileInput) (*store.AgentSessionFile, error) {
	return s.saveWithCommittedEvent(func(tx *gorm.DB) (*store.AgentSessionFile, *store.AgentEvent, error) {
		return s.save(tx, actor, sessionID, in, "upload")
	})
}

func (s *SessionFileService) saveArtifactWithEvent(
	tx *gorm.DB, actor *Identity, sessionID int64, in SessionFileInput,
) (*store.AgentSessionFile, *store.AgentEvent, error) {
	return s.save(tx, actor, sessionID, in, "artifact")
}

func (s *SessionFileService) SaveArtifact(actor *Identity, sessionID int64, in SessionFileInput) (*store.AgentSessionFile, error) {
	return s.saveWithCommittedEvent(func(tx *gorm.DB) (*store.AgentSessionFile, *store.AgentEvent, error) {
		return s.saveArtifactWithEvent(tx, actor, sessionID, in)
	})
}

func (s *SessionFileService) saveArtifact(tx *gorm.DB, actor *Identity, sessionID int64, in SessionFileInput) (*store.AgentSessionFile, error) {
	file, _, err := s.saveArtifactWithEvent(tx, actor, sessionID, in)
	return file, err
}

func (s *SessionFileService) saveContextSnapshot(tx *gorm.DB, actor *Identity, sessionID int64, in SessionFileInput) (*store.AgentSessionFile, error) {
	file, _, err := s.save(tx, actor, sessionID, in, "context")
	return file, err
}

func validSessionFileStoragePath(file *store.AgentSessionFile) bool {
	if file.StoragePath == "" || filepath.IsAbs(file.StoragePath) || filepath.Clean(file.StoragePath) != file.StoragePath {
		return false
	}
	return filepath.Dir(file.StoragePath) == strconv.FormatInt(file.SessionID, 10)
}

func (s *SessionFileService) Open(actor *Identity, fileID int64) (*store.AgentSessionFile, *os.File, error) {
	if actor == nil || actor.UserID <= 0 {
		return nil, nil, ErrForbidden
	}
	if fileID <= 0 {
		return nil, nil, fmt.Errorf("%w: file_id 非法", ErrInvalidArgument)
	}
	var metadata store.AgentSessionFile
	err := s.db.Where("id = ?", fileID).Take(&metadata).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("查询 Session 文件元数据: %w", err)
	}
	var session store.AgentSession
	err = s.db.Select("id", "project_id").Where("id = ?", metadata.SessionID).Take(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("查询 Session 文件所属会话: %w", err)
	}
	if err := authorizeProjectResource(s.db, actor, session.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, nil, err
	}
	if !validSessionFileStoragePath(&metadata) {
		return nil, nil, fmt.Errorf("Session 文件存储路径非法")
	}
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, nil, fmt.Errorf("打开 Session 文件根目录: %w", err)
	}
	file, err := root.Open(metadata.StoragePath)
	closeErr := root.Close()
	if err != nil {
		return nil, nil, fmt.Errorf("打开 Session 文件: %w", err)
	}
	if closeErr != nil {
		_ = file.Close()
		return nil, nil, fmt.Errorf("关闭 Session 文件根目录: %w", closeErr)
	}
	return &metadata, file, nil
}
