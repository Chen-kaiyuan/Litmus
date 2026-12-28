package service

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	maxSkillContentBytes = 20 * 1024 * 1024
	maxSkillFiles        = 200
)

var numberedSkillListPattern = regexp.MustCompile(`^\d+[.)]\s+`)

type SkillsService struct{ db *gorm.DB }

func NewSkillsService(db *gorm.DB) *SkillsService { return &SkillsService{db: db} }

type SkillFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type SkillInput struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Origin      string      `json:"origin,omitempty"`
	From        string      `json:"from,omitempty"`
	ContentMD   string      `json:"contentMd"`
	Files       []SkillFile `json:"files,omitempty"`
}

type SkillVersionInput struct {
	ContentMD string      `json:"contentMd"`
	Files     []SkillFile `json:"files,omitempty"`
}

type KnowledgeSkillInput struct {
	DocumentID  int64       `json:"documentId"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	ContentMD   string      `json:"contentMd"`
	Files       []SkillFile `json:"files,omitempty"`
}

type SkillInfo struct {
	ID               int64     `json:"id"`
	ProjectID        int64     `json:"projectId"`
	Name             string    `json:"name"`
	Description      string    `json:"description"`
	Origin           string    `json:"origin"`
	From             string    `json:"from"`
	SourceDocumentID *int64    `json:"sourceDocumentId,omitempty"`
	CurrentVersion   int       `json:"currentVersion"`
	MarketEntryID    *int64    `json:"marketEntryId,omitempty"`
	MarketVersion    int       `json:"marketVersion"`
	CreatedBy        int64     `json:"createdBy"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

type SkillVersionInfo struct {
	ID        int64       `json:"id"`
	SkillID   int64       `json:"skillId"`
	Version   int         `json:"version"`
	ContentMD string      `json:"contentMd"`
	Files     []SkillFile `json:"files"`
	CreatedBy int64       `json:"createdBy"`
	CreatedAt time.Time   `json:"createdAt"`
}

type SkillDiffLine struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	OldLine int    `json:"oldLine,omitempty"`
	NewLine int    `json:"newLine,omitempty"`
}

type SkillDiff struct {
	SkillID     int64           `json:"skillId"`
	FromVersion int             `json:"fromVersion"`
	ToVersion   int             `json:"toVersion"`
	Lines       []SkillDiffLine `json:"lines"`
}

type SkillDownload struct {
	FileName    string
	ContentType string
	Data        []byte
}

type SkillDraft struct {
	DocumentID    int64    `json:"documentId"`
	DocumentTitle string   `json:"documentTitle"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	ContentMD     string   `json:"contentMd"`
	Checklist     []string `json:"checklist"`
}

func (s *SkillsService) CreateSkill(actor *Identity, projectID int64, in SkillInput) (*SkillInfo, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeWrite); err != nil {
		return nil, err
	}
	in.Origin = "manual"
	return s.createSkillRecord(actor.UserID, projectID, in, nil)
}

func (s *SkillsService) createSkillRecord(userID, projectID int64, in SkillInput, sourceDocumentID *int64) (*SkillInfo, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.Origin = strings.TrimSpace(in.Origin)
	if in.Origin == "" {
		in.Origin = "manual"
	}
	if err := validateSkillPackage(in.Name, in.Description, in.Origin, in.ContentMD, in.Files); err != nil {
		return nil, err
	}
	filesJSON, err := marshalSkillFiles(in.Files)
	if err != nil {
		return nil, err
	}
	var row store.Skill
	err = s.db.Transaction(func(tx *gorm.DB) error {
		row = store.Skill{
			ID: store.NewID(), ProjectID: projectID, Name: in.Name, Description: in.Description,
			Origin: in.Origin, From: strings.TrimSpace(in.From), SourceDocumentID: sourceDocumentID,
			CurrentVersion: 1, CreatedBy: userID,
		}
		if err := tx.Create(&row).Error; err != nil {
			return mapSkillWriteError(err)
		}
		version := store.SkillVersion{ID: store.NewID(), SkillID: row.ID, Version: 1, ContentMD: in.ContentMD, FilesJSON: filesJSON, CreatedBy: userID}
		if err := tx.Create(&version).Error; err != nil {
			return mapSkillWriteError(err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	info := skillInfoFromModel(row)
	return &info, nil
}

func (s *SkillsService) ListSkills(actor *Identity, projectID int64, query, origin string) ([]SkillInfo, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	q := s.db.Where("project_id = ?", projectID)
	if search := strings.TrimSpace(query); search != "" {
		like := "%" + strings.ToLower(search) + "%"
		q = q.Where("(LOWER(name) LIKE ? OR LOWER(description) LIKE ?)", like, like)
	}
	if origin = strings.TrimSpace(origin); origin != "" {
		if !validSkillOrigin(origin) {
			return nil, fmt.Errorf("%w: invalid origin", ErrInvalidArgument)
		}
		q = q.Where("origin = ?", origin)
	}
	var rows []store.Skill
	if err := q.Order("updated_at DESC, id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]SkillInfo, 0, len(rows))
	for _, row := range rows {
		items = append(items, skillInfoFromModel(row))
	}
	return items, nil
}

func (s *SkillsService) GetSkill(actor *Identity, projectID, skillID int64) (*SkillInfo, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	row, err := s.findSkill(projectID, skillID)
	if err != nil {
		return nil, err
	}
	info := skillInfoFromModel(*row)
	return &info, nil
}

func (s *SkillsService) findSkill(projectID, skillID int64) (*store.Skill, error) {
	if projectID <= 0 || skillID <= 0 {
		return nil, fmt.Errorf("%w: invalid project or skill id", ErrInvalidArgument)
	}
	var row store.Skill
	if err := s.db.Where("id = ? AND project_id = ?", skillID, projectID).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: skill", ErrNotFound)
		}
		return nil, err
	}
	return &row, nil
}

func (s *SkillsService) CreateSkillVersion(actor *Identity, projectID, skillID int64, in SkillVersionInput) (*SkillVersionInfo, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeWrite); err != nil {
		return nil, err
	}
	if err := validateSkillPackage("version", "", "manual", in.ContentMD, in.Files); err != nil {
		return nil, err
	}
	filesJSON, err := marshalSkillFiles(in.Files)
	if err != nil {
		return nil, err
	}
	var created store.SkillVersion
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var skill store.Skill
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND project_id = ?", skillID, projectID).Take(&skill).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w: skill", ErrNotFound)
			}
			return err
		}
		created = store.SkillVersion{
			ID: store.NewID(), SkillID: skillID, Version: skill.CurrentVersion + 1,
			ContentMD: in.ContentMD, FilesJSON: filesJSON, CreatedBy: actor.UserID,
		}
		if err := tx.Create(&created).Error; err != nil {
			return mapSkillWriteError(err)
		}
		if err := tx.Model(&store.Skill{}).Where("id = ? AND project_id = ?", skillID, projectID).
			Updates(map[string]any{"current_version": created.Version, "updated_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return skillVersionInfoFromModel(created)
}

func (s *SkillsService) ListSkillVersions(actor *Identity, projectID, skillID int64) ([]SkillVersionInfo, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	if _, err := s.findSkill(projectID, skillID); err != nil {
		return nil, err
	}
	var rows []store.SkillVersion
	if err := s.db.Where("skill_id = ?", skillID).Order("version ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]SkillVersionInfo, 0, len(rows))
	for _, row := range rows {
		item, err := skillVersionInfoFromModel(row)
		if err != nil {
			return nil, err
		}
		items = append(items, *item)
	}
	return items, nil
}

func (s *SkillsService) GetSkillVersion(actor *Identity, projectID, skillID int64, version int) (*SkillVersionInfo, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	row, err := s.findSkillVersion(projectID, skillID, version)
	if err != nil {
		return nil, err
	}
	return skillVersionInfoFromModel(*row)
}

func (s *SkillsService) findSkillVersion(projectID, skillID int64, version int) (*store.SkillVersion, error) {
	skill, err := s.findSkill(projectID, skillID)
	if err != nil {
		return nil, err
	}
	if version == 0 {
		version = skill.CurrentVersion
	}
	if version < 1 {
		return nil, fmt.Errorf("%w: version must be positive", ErrInvalidArgument)
	}
	var row store.SkillVersion
	if err := s.db.Where("skill_id = ? AND version = ?", skillID, version).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: skill version", ErrNotFound)
		}
		return nil, err
	}
	return &row, nil
}

func (s *SkillsService) DiffSkillVersions(actor *Identity, projectID, skillID int64, fromVersion, toVersion int) (*SkillDiff, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	if fromVersion < 1 || toVersion < 1 {
		return nil, fmt.Errorf("%w: diff versions must be positive", ErrInvalidArgument)
	}
	from, err := s.findSkillVersion(projectID, skillID, fromVersion)
	if err != nil {
		return nil, err
	}
	to, err := s.findSkillVersion(projectID, skillID, toVersion)
	if err != nil {
		return nil, err
	}
	return &SkillDiff{SkillID: skillID, FromVersion: fromVersion, ToVersion: toVersion, Lines: diffSkillLines(from.ContentMD, to.ContentMD)}, nil
}

func (s *SkillsService) DownloadSkillVersion(actor *Identity, projectID, skillID int64, version int) (*SkillDownload, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	row, err := s.findSkillVersion(projectID, skillID, version)
	if err != nil {
		return nil, err
	}
	files, err := unmarshalSkillFiles(row.FilesJSON)
	if err != nil {
		return nil, err
	}
	base := "skill-" + strconv.FormatInt(skillID, 10) + "-v" + strconv.Itoa(row.Version)
	if len(files) == 0 {
		return &SkillDownload{FileName: base + ".md", ContentType: "text/markdown; charset=utf-8", Data: []byte(row.ContentMD)}, nil
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	entries := append([]SkillFile{{Path: "SKILL.md", Content: row.ContentMD}}, files...)
	for _, file := range entries {
		w, err := zw.Create(file.Path)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(file.Content)); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return &SkillDownload{FileName: base + ".zip", ContentType: "application/zip", Data: buf.Bytes()}, nil
}

func (s *SkillsService) DistillSkillPreview(actor *Identity, documentID int64) (*SkillDraft, error) {
	doc, err := NewKnowledgeService(s.db).GetKnowledgeDoc(actor, documentID)
	if err != nil {
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, doc.ProjectID, ResKnowledge, ScopeWrite); err != nil {
		return nil, err
	}
	checklist := distillChecklist(doc.ContentMd)
	name := strings.TrimSpace(doc.Title)
	var content strings.Builder
	content.WriteString("# " + name + "\n\n")
	content.WriteString("> Distilled from knowledge document #" + strconv.FormatInt(doc.ID, 10) + ": " + name + "\n\n")
	for _, item := range checklist {
		content.WriteString("- [ ] " + item + "\n")
	}
	return &SkillDraft{
		DocumentID: doc.ID, DocumentTitle: doc.Title, Name: name,
		Description: "Distilled from " + name, ContentMD: content.String(), Checklist: checklist,
	}, nil
}

func (s *SkillsService) CreateSkillFromKnowledge(actor *Identity, projectID int64, in KnowledgeSkillInput) (*SkillInfo, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResKnowledge, ScopeWrite); err != nil {
		return nil, err
	}
	doc, err := NewKnowledgeService(s.db).GetKnowledgeDoc(actor, in.DocumentID)
	if err != nil {
		return nil, err
	}
	if doc.ProjectID != projectID {
		return nil, fmt.Errorf("%w: knowledge document", ErrNotFound)
	}
	draft, err := s.DistillSkillPreview(actor, in.DocumentID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = draft.Name
	}
	if strings.TrimSpace(in.Description) == "" {
		in.Description = draft.Description
	}
	if strings.TrimSpace(in.ContentMD) == "" {
		in.ContentMD = draft.ContentMD
	}
	documentID := doc.ID
	return s.createSkillRecord(actor.UserID, projectID, SkillInput{
		Name: in.Name, Description: in.Description, Origin: "knowledge",
		From: "knowledge:" + strconv.FormatInt(doc.ID, 10), ContentMD: in.ContentMD, Files: in.Files,
	}, &documentID)
}

func validateSkillPackage(name, description, origin, contentMD string, files []SkillFile) error {
	if strings.TrimSpace(name) == "" || len(name) > 200 || len(description) > 2000 {
		return fmt.Errorf("%w: invalid skill name or description", ErrInvalidArgument)
	}
	if !validSkillOrigin(origin) || !utf8.ValidString(contentMD) || strings.TrimSpace(contentMD) == "" {
		return fmt.Errorf("%w: invalid skill origin or content", ErrInvalidArgument)
	}
	if len(files)+1 > maxSkillFiles {
		return fmt.Errorf("%w: skill packages are limited to %d files", ErrUnprocessable, maxSkillFiles)
	}
	total := int64(len(contentMD))
	seen := map[string]bool{"skill.md": true}
	for _, file := range files {
		clean := path.Clean(strings.TrimSpace(file.Path))
		if clean == "." || clean == "" || strings.HasPrefix(clean, "/") || clean == ".." || strings.HasPrefix(clean, "../") ||
			len(clean) > 1024 || !utf8.ValidString(clean) || !utf8.ValidString(file.Content) {
			return fmt.Errorf("%w: invalid additional file path or content", ErrInvalidArgument)
		}
		key := strings.ToLower(clean)
		if seen[key] {
			return fmt.Errorf("%w: duplicate or reserved file path", ErrInvalidArgument)
		}
		seen[key] = true
		total += int64(len(file.Content))
	}
	if total > maxSkillContentBytes {
		return fmt.Errorf("%w: skill versions are limited to %d bytes", ErrUnprocessable, maxSkillContentBytes)
	}
	return nil
}

func validSkillOrigin(origin string) bool {
	switch origin {
	case "manual", "knowledge", "backtest", "market":
		return true
	default:
		return false
	}
}

func marshalSkillFiles(files []SkillFile) (string, error) {
	if files == nil {
		files = []SkillFile{}
	}
	data, err := json.Marshal(files)
	return string(data), err
}

func unmarshalSkillFiles(raw string) ([]SkillFile, error) {
	if strings.TrimSpace(raw) == "" {
		return []SkillFile{}, nil
	}
	var files []SkillFile
	if err := json.Unmarshal([]byte(raw), &files); err != nil {
		return nil, fmt.Errorf("decode skill files: %w", err)
	}
	if files == nil {
		files = []SkillFile{}
	}
	return files, nil
}

func skillInfoFromModel(row store.Skill) SkillInfo {
	return SkillInfo{
		ID: row.ID, ProjectID: row.ProjectID, Name: row.Name, Description: row.Description,
		Origin: row.Origin, From: row.From, SourceDocumentID: row.SourceDocumentID,
		CurrentVersion: row.CurrentVersion, MarketEntryID: row.MarketEntryID, MarketVersion: row.MarketVersion,
		CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func skillVersionInfoFromModel(row store.SkillVersion) (*SkillVersionInfo, error) {
	files, err := unmarshalSkillFiles(row.FilesJSON)
	if err != nil {
		return nil, err
	}
	return &SkillVersionInfo{
		ID: row.ID, SkillID: row.SkillID, Version: row.Version, ContentMD: row.ContentMD,
		Files: files, CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt,
	}, nil
}

func mapSkillWriteError(err error) error {
	if err == nil {
		return nil
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "unique") || strings.Contains(message, "duplicate") {
		return fmt.Errorf("%w: skill name or version already exists", ErrConflict)
	}
	return err
}

func distillChecklist(content string) []string {
	lines := strings.Split(content, "\n")
	candidates := make([]string, 0, 8)
	seen := map[string]bool{}
	appendCandidate := func(value string) {
		value = strings.TrimSpace(value)
		value = numberedSkillListPattern.ReplaceAllString(value, "")
		value = strings.TrimSpace(strings.TrimLeft(value, "#-*+> "))
		value = strings.TrimSpace(strings.TrimPrefix(value, "[ ]"))
		value = strings.TrimSpace(strings.TrimPrefix(value, "[x]"))
		value = strings.TrimSpace(strings.TrimPrefix(value, "[X]"))
		if value == "" || seen[value] || len(candidates) >= 8 {
			return
		}
		seen[value] = true
		candidates = append(candidates, value)
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "+") || numberedSkillListPattern.MatchString(trimmed) {
			appendCandidate(trimmed)
		}
	}
	if len(candidates) == 0 {
		for _, line := range lines {
			appendCandidate(line)
		}
	}
	if len(candidates) == 0 {
		candidates = append(candidates, "Review the source knowledge and define acceptance criteria")
	}
	return candidates
}

func diffSkillLines(oldContent, newContent string) []SkillDiffLine {
	oldLines := strings.Split(oldContent, "\n")
	newLines := strings.Split(newContent, "\n")
	if len(oldLines)*len(newLines) > 4_000_000 {
		return diffLargeSkillLines(oldLines, newLines)
	}
	lcs := make([][]int, len(oldLines)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(newLines)+1)
	}
	for i := len(oldLines) - 1; i >= 0; i-- {
		for j := len(newLines) - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}
	result := []SkillDiffLine{}
	i, j := 0, 0
	for i < len(oldLines) || j < len(newLines) {
		switch {
		case i < len(oldLines) && j < len(newLines) && oldLines[i] == newLines[j]:
			result = append(result, SkillDiffLine{Type: "context", Text: oldLines[i], OldLine: i + 1, NewLine: j + 1})
			i++
			j++
		case j < len(newLines) && (i == len(oldLines) || lcs[i][j+1] > lcs[i+1][j]):
			result = append(result, SkillDiffLine{Type: "add", Text: newLines[j], NewLine: j + 1})
			j++
		default:
			result = append(result, SkillDiffLine{Type: "remove", Text: oldLines[i], OldLine: i + 1})
			i++
		}
	}
	return result
}

func diffLargeSkillLines(oldLines, newLines []string) []SkillDiffLine {
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix && oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}
	result := make([]SkillDiffLine, 0, prefix+suffix+len(oldLines)+len(newLines))
	for i := 0; i < prefix; i++ {
		result = append(result, SkillDiffLine{Type: "context", Text: oldLines[i], OldLine: i + 1, NewLine: i + 1})
	}
	for i := prefix; i < len(oldLines)-suffix; i++ {
		result = append(result, SkillDiffLine{Type: "remove", Text: oldLines[i], OldLine: i + 1})
	}
	for j := prefix; j < len(newLines)-suffix; j++ {
		result = append(result, SkillDiffLine{Type: "add", Text: newLines[j], NewLine: j + 1})
	}
	for i := len(oldLines) - suffix; i < len(oldLines); i++ {
		result = append(result, SkillDiffLine{Type: "context", Text: oldLines[i], OldLine: i + 1, NewLine: len(newLines) - (len(oldLines) - i) + 1})
	}
	return result
}
