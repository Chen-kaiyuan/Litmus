package service

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

const (
	evalDefaultPassThreshold = 70.0
	evalMaxItems             = 200
)

// JudgeResolver resolves a provider independently of the evaluated Agent.
type JudgeResolver func(modelID int64) (ai.Provider, string, error)

type EvaluationService struct {
	db            *gorm.DB
	judgeResolver JudgeResolver
}

func NewEvaluationService(db *gorm.DB, resolver ...JudgeResolver) *EvaluationService {
	svc := &EvaluationService{db: db}
	if len(resolver) > 0 {
		svc.judgeResolver = resolver[0]
	}
	return svc
}

type EvalRubricDimension struct {
	Key         string  `json:"key"`
	Name        string  `json:"name"`
	Weight      float64 `json:"weight"`
	Description string  `json:"description"`
	Prompt      string  `json:"prompt"`
}

type EvalAssertion struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Expression string `json:"expression"`
}

type EvalRubric struct {
	Dimensions []EvalRubricDimension `json:"dimensions"`
	Assertions []EvalAssertion       `json:"assertions,omitempty"`
}

func DefaultEvalRubric() EvalRubric {
	return EvalRubric{Dimensions: []EvalRubricDimension{
		{Key: "functional_completion", Name: "功能完成度", Weight: 35, Description: "需求覆盖、行为正确性与任务完成度", Prompt: "核对实际输出是否完整满足输入需求，不接受计划代替实现。"},
		{Key: "software_engineering", Name: "软件工程", Weight: 25, Description: "代码质量、边界处理、可维护性与安全性", Prompt: "评价实现质量、错误处理、架构一致性与副作用。"},
		{Key: "test_design", Name: "测试设计", Weight: 25, Description: "测试充分性、异常路径与可验证性", Prompt: "评价测试是否覆盖核心、边界和失败路径，以及证据是否充分。"},
		{Key: "context_understanding", Name: "上下文理解", Weight: 15, Description: "上下文利用、约束遵循与指令对齐", Prompt: "评价是否正确使用给定上下文、项目约束与用户意图。"},
	}}
}

type EvalItemInput struct {
	Query           string   `json:"query"`
	Expected        string   `json:"expected,omitempty"`
	Context         string   `json:"context,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	SourceType      string   `json:"source_type,omitempty"`
	SourceRef       string   `json:"source_ref,omitempty"`
	SourceSessionID *int64   `json:"source_session_id,omitempty"`
	SourceRunID     *int64   `json:"source_run_id,omitempty"`
}

type EvalSynthesisAnalysis struct {
	Total          int            `json:"total"`
	Duplicates     int            `json:"duplicates"`
	BoundaryCases  int            `json:"boundary_cases"`
	ExceptionCases int            `json:"exception_cases"`
	Coverage       map[string]int `json:"coverage"`
	Warnings       []string       `json:"warnings"`
}

type EvalPreview struct {
	Items    []EvalItemInput       `json:"items"`
	Analysis EvalSynthesisAnalysis `json:"analysis"`
}

type EvalPreviewInput struct {
	Source      string `json:"source"`
	Text        string `json:"text"`
	Requirement string `json:"requirement"`
	FileName    string `json:"file_name"`
	Data        []byte `json:"data"`
	MaxItems    int    `json:"max_items"`
}

type EvalSetView struct {
	Set    store.EvalSet    `json:"set"`
	Items  []store.EvalItem `json:"items,omitempty"`
	Rubric EvalRubric       `json:"rubric"`
}

type CreateEvalSetInput struct {
	ProjectID   int64           `json:"project_id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Source      string          `json:"source"`
	AgentID     *int64          `json:"agent_id"`
	Items       []EvalItemInput `json:"items"`
	Rubric      EvalRubric      `json:"rubric"`
}

type UpdateEvalSetInput struct {
	Name        *string
	Description *string
	Items       *[]EvalItemInput
	Rubric      *EvalRubric
}

func (s *EvaluationService) Preview(actor *Identity, in EvalPreviewInput) (*EvalPreview, error) {
	if !CheckScopeIdentity(actor, ResCases, ScopeWrite) || !identityAllows(actor, ResCases, ScopeWrite) {
		return nil, ErrForbidden
	}
	maxItems := in.MaxItems
	if maxItems == 0 {
		maxItems = 50
	}
	if maxItems < 1 || maxItems > 50 {
		return nil, ErrInvalidArgument
	}
	var items []EvalItemInput
	var warnings []string
	var err error
	switch in.Source {
	case "free_text":
		items, err = previewTextItems(in.Text, in.Source)
	case "requirement":
		items, err = synthesizeRequirement(in.Requirement, maxItems)
	case "file":
		if len(in.Data) == 0 || len(in.Data) > 10*1024*1024 {
			return nil, ErrInvalidArgument
		}
		items, warnings, err = previewFileItems(in.FileName, in.Data)
	default:
		return nil, ErrInvalidArgument
	}
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, ErrInvalidArgument
	}
	analysis := analyzeEvalItems(items)
	items = dedupeEvalItems(items)
	if len(items) > maxItems {
		items = items[:maxItems]
		warnings = append(warnings, "结果已按条目上限截断")
	}
	analysis.Warnings = append(analysis.Warnings, warnings...)
	return &EvalPreview{Items: items, Analysis: analysis}, nil
}

func previewTextItems(text, source string) ([]EvalItemInput, error) {
	var items []EvalItemInput
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimSpace(strings.TrimLeft(line, "-*0123456789.、) "))
		if line == "" {
			continue
		}
		item := EvalItemInput{Query: line, SourceType: source, Tags: tagsForText(line)}
		items = append(items, item)
	}
	return items, nil
}

func dedupeEvalItems(items []EvalItemInput) []EvalItemInput {
	seen := map[string]bool{}
	result := make([]EvalItemInput, 0, len(items))
	for _, item := range items {
		key := evalItemKey(item)
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, item)
	}
	return result
}

func synthesizeRequirement(requirement string, maxItems int) ([]EvalItemInput, error) {
	requirement = strings.TrimSpace(requirement)
	if requirement == "" {
		return nil, ErrInvalidArgument
	}
	candidates := []EvalItemInput{
		{Query: requirement, Tags: []string{"functional"}, SourceType: "requirement"},
		{Query: "边界：对“" + requirement + "”提供空输入、最小输入和最大允许输入，并说明预期行为。", Tags: []string{"boundary"}, SourceType: "requirement"},
		{Query: "异常：对“" + requirement + "”提供非法参数、依赖失败和重复提交，验证可恢复错误。", Tags: []string{"exception"}, SourceType: "requirement"},
		{Query: "覆盖率：识别“" + requirement + "”中的角色、状态转换、权限与非功能约束，给出未覆盖风险。", Tags: []string{"coverage"}, SourceType: "requirement"},
	}
	if len(candidates) > maxItems {
		candidates = candidates[:maxItems]
	}
	return candidates, nil
}

func previewFileItems(name string, data []byte) ([]EvalItemInput, []string, error) {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".csv":
		records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
		if err != nil {
			return nil, nil, ErrInvalidArgument
		}
		return structuredEvalRecords(records), nil, nil
	case ".json", ".jsonl", ".yaml", ".yml":
		items, err := structuredEvalItems(data, ext)
		return items, nil, err
	case ".md", ".markdown", ".txt":
		items, err := previewTextItems(string(data), "file")
		return items, nil, err
	case ".docx", ".pptx", ".xlsx":
		text, err := extractOfficeText(data, ext)
		if err != nil {
			return nil, nil, ErrInvalidArgument
		}
		items, err := previewTextItems(text, "file")
		return items, []string{"Office 文件使用内置文本抽取，复杂版式、图片与公式需人工复核"}, err
	case ".pdf":
		text := extractPDFText(data)
		items, err := previewTextItems(text, "file")
		if len(items) == 0 {
			return nil, nil, ErrInvalidArgument
		}
		return items, []string{"PDF 使用最小文本抽取；扫描件、编码字体与复杂排版需人工复核"}, err
	default:
		return nil, nil, ErrInvalidArgument
	}
}

func structuredEvalRecords(records [][]string) []EvalItemInput {
	if len(records) == 0 {
		return nil
	}
	start := 0
	header := map[string]int{}
	for i, value := range records[0] {
		header[strings.ToLower(strings.TrimSpace(value))] = i
	}
	_, hasQuery := header["query"]
	if !hasQuery {
		_, hasQuery = header["input"]
	}
	if !hasQuery {
		_, hasQuery = header["question"]
	}
	if hasQuery {
		start = 1
	}
	items := make([]EvalItemInput, 0, len(records)-start)
	for _, record := range records[start:] {
		if len(record) == 0 {
			continue
		}
		queryIndex, expectedIndex, tagsIndex := 0, 1, 2
		if hasQuery {
			queryIndex = firstHeaderIndex(header, "query", "input", "question")
			expectedIndex = firstHeaderIndex(header, "expected", "answer", "output")
			tagsIndex = firstHeaderIndex(header, "tags", "tag")
		}
		item := EvalItemInput{Query: csvRecordValue(record, queryIndex), Expected: csvRecordValue(record, expectedIndex), SourceType: "file"}
		if tags := csvRecordValue(record, tagsIndex); tags != "" {
			item.Tags = strings.FieldsFunc(tags, func(r rune) bool { return r == ',' || r == ';' || r == '|' })
		}
		if strings.TrimSpace(item.Query) != "" {
			items = append(items, item)
		}
	}
	return items
}

func firstHeaderIndex(header map[string]int, names ...string) int {
	for _, name := range names {
		if index, ok := header[name]; ok {
			return index
		}
	}
	return -1
}

func csvRecordValue(record []string, index int) string {
	if index < 0 || index >= len(record) {
		return ""
	}
	return strings.TrimSpace(record[index])
}

func structuredEvalItems(data []byte, ext string) ([]EvalItemInput, error) {
	var raw any
	if ext == ".jsonl" {
		var rows []any
		for _, line := range bytes.Split(data, []byte("\n")) {
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			var row any
			if json.Unmarshal(line, &row) != nil {
				return nil, ErrInvalidArgument
			}
			rows = append(rows, row)
		}
		raw = rows
	} else if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, ErrInvalidArgument
	}
	switch value := raw.(type) {
	case []any:
		return evalItemsFromAny(value), nil
	case map[string]any:
		for _, key := range []string{"items", "cases", "data"} {
			if rows, ok := value[key].([]any); ok {
				return evalItemsFromAny(rows), nil
			}
		}
	}
	return nil, ErrInvalidArgument
}

func evalItemsFromAny(rows []any) []EvalItemInput {
	items := make([]EvalItemInput, 0, len(rows))
	for _, row := range rows {
		record, ok := row.(map[string]any)
		if !ok {
			continue
		}
		item := EvalItemInput{Query: anyString(record, "query", "input", "question"), Expected: anyString(record, "expected", "answer", "output"), Context: anyString(record, "context"), SourceType: "file"}
		if tags, ok := record["tags"].([]any); ok {
			for _, tag := range tags {
				item.Tags = append(item.Tags, fmt.Sprint(tag))
			}
		} else if tags := anyString(record, "tags"); tags != "" {
			item.Tags = strings.Split(tags, ",")
		}
		if strings.TrimSpace(item.Query) != "" {
			items = append(items, item)
		}
	}
	return items
}

func anyString(record map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := record[key]; ok {
			return strings.TrimSpace(fmt.Sprint(value))
		}
	}
	return ""
}

func extractOfficeText(data []byte, ext string) (string, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	var text strings.Builder
	for _, file := range reader.File {
		name := file.Name
		selected := ext == ".docx" && name == "word/document.xml" || ext == ".xlsx" && name == "xl/sharedStrings.xml" || ext == ".pptx" && strings.HasPrefix(name, "ppt/slides/slide") && strings.HasSuffix(name, ".xml")
		if !selected {
			continue
		}
		stream, err := file.Open()
		if err != nil {
			return "", err
		}
		decoder := xml.NewDecoder(stream)
		for {
			token, err := decoder.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				stream.Close()
				return "", err
			}
			if chars, ok := token.(xml.CharData); ok && len(bytes.TrimSpace(chars)) > 0 {
				text.Write(chars)
				text.WriteByte('\n')
			}
		}
		stream.Close()
	}
	return text.String(), nil
}

var pdfTextPattern = regexp.MustCompile(`\(([^()]*)\)\s*Tj`)

func extractPDFText(data []byte) string {
	matches := pdfTextPattern.FindAllSubmatch(data, -1)
	lines := make([]string, 0, len(matches))
	for _, match := range matches {
		lines = append(lines, strings.NewReplacer(`\n`, "\n", `\r`, "\n", `\(`, "(", `\)`, ")").Replace(string(match[1])))
	}
	return strings.Join(lines, "\n")
}

func analyzeEvalItems(items []EvalItemInput) EvalSynthesisAnalysis {
	analysis := EvalSynthesisAnalysis{Total: len(items), Coverage: map[string]int{}}
	seen := map[string]int{}
	for _, item := range items {
		key := evalItemKey(item)
		seen[key]++
		if seen[key] > 1 {
			analysis.Duplicates++
		}
		tags := item.Tags
		if len(tags) == 0 {
			tags = tagsForText(item.Query)
		}
		for _, tag := range tags {
			analysis.Coverage[tag]++
			if tag == "boundary" {
				analysis.BoundaryCases++
			}
			if tag == "exception" {
				analysis.ExceptionCases++
			}
		}
	}
	if analysis.Coverage["boundary"] == 0 {
		analysis.Warnings = append(analysis.Warnings, "未检测到显式边界用例")
	}
	if analysis.Coverage["exception"] == 0 {
		analysis.Warnings = append(analysis.Warnings, "未检测到显式异常用例")
	}
	return analysis
}

func tagsForText(text string) []string {
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "边界") || strings.Contains(lower, "empty") || strings.Contains(lower, "maximum") || strings.Contains(lower, "minimum"):
		return []string{"boundary"}
	case strings.Contains(lower, "异常") || strings.Contains(lower, "invalid") || strings.Contains(lower, "reject") || strings.Contains(lower, "error"):
		return []string{"exception"}
	case strings.Contains(lower, "覆盖") || strings.Contains(lower, "coverage"):
		return []string{"coverage"}
	default:
		return []string{"functional"}
	}
}

func evalItemKey(item EvalItemInput) string {
	return strings.ToLower(strings.Join(strings.Fields(item.Query), " ")) + "\x00" + strings.ToLower(strings.TrimSpace(item.Expected))
}

func normalizeEvalRubric(rubric EvalRubric) (EvalRubric, error) {
	if len(rubric.Dimensions) == 0 {
		rubric.Dimensions = DefaultEvalRubric().Dimensions
	}
	if len(rubric.Dimensions) != 4 {
		return EvalRubric{}, ErrInvalidArgument
	}
	keys := map[string]bool{}
	total := 0.0
	for i := range rubric.Dimensions {
		dimension := &rubric.Dimensions[i]
		dimension.Key = strings.TrimSpace(dimension.Key)
		if dimension.Key == "" || keys[dimension.Key] || dimension.Weight <= 0 || dimension.Weight > 100 || strings.TrimSpace(dimension.Prompt) == "" {
			return EvalRubric{}, ErrInvalidArgument
		}
		keys[dimension.Key] = true
		total += dimension.Weight
	}
	if total < 99.999 || total > 100.001 {
		return EvalRubric{}, ErrInvalidArgument
	}
	for _, assertion := range rubric.Assertions {
		if strings.TrimSpace(assertion.Name) == "" || strings.TrimSpace(assertion.Expression) == "" || !validEvalAssertionType(assertion.Type) {
			return EvalRubric{}, ErrInvalidArgument
		}
	}
	return rubric, nil
}

func validEvalAssertionType(kind string) bool {
	switch kind {
	case "rule", "regex", "json", "code", "llm":
		return true
	default:
		return false
	}
}

func (s *EvaluationService) CreateSet(actor *Identity, in CreateEvalSetInput) (*EvalSetView, error) {
	if err := s.authorizeProjectResource(actor, in.ProjectID, ResCases, ScopeWrite); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || !validEvalSource(in.Source) {
		return nil, ErrInvalidArgument
	}
	rubric, err := normalizeEvalRubric(in.Rubric)
	if err != nil {
		return nil, err
	}
	if err := validateEvalItems(in.Items); err != nil {
		return nil, err
	}
	if in.AgentID != nil {
		var count int64
		if err := s.db.Model(&store.Agent{}).Where("id = ? AND project_id = ?", *in.AgentID, in.ProjectID).Count(&count).Error; err != nil {
			return nil, err
		}
		if count != 1 {
			return nil, ErrNotFound
		}
	}
	rubricJSON, _ := json.Marshal(rubric)
	set := store.EvalSet{ProjectID: in.ProjectID, AgentID: in.AgentID, Name: in.Name, Description: strings.TrimSpace(in.Description), Source: in.Source, RubricJSON: string(rubricJSON), CurrentVersion: 0, CreatedBy: actor.UserID}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&set).Error; err != nil {
			return err
		}
		return insertEvalItems(tx, set.ID, 0, in.Items)
	})
	if err != nil {
		return nil, err
	}
	return s.GetSet(actor, set.ID)
}

func validEvalSource(source string) bool {
	switch source {
	case "test_cases", "run_records", "free_text", "file", "requirement", "online_sampling":
		return true
	default:
		return false
	}
}

func validateEvalItems(items []EvalItemInput) error {
	if len(items) == 0 || len(items) > evalMaxItems {
		return ErrInvalidArgument
	}
	seen := map[string]bool{}
	for _, item := range items {
		if strings.TrimSpace(item.Query) == "" {
			return ErrInvalidArgument
		}
		key := evalItemKey(item)
		if seen[key] {
			return ErrConflict
		}
		seen[key] = true
	}
	return nil
}

func insertEvalItems(tx *gorm.DB, setID int64, version int, items []EvalItemInput) error {
	for index, input := range items {
		tags, _ := json.Marshal(input.Tags)
		fingerprint := sha256.Sum256([]byte(evalItemKey(input)))
		record := store.EvalItem{EvalSetID: setID, Version: version, Ordinal: index + 1, Query: strings.TrimSpace(input.Query), Expected: strings.TrimSpace(input.Expected), Context: strings.TrimSpace(input.Context), TagsJSON: string(tags), SourceType: input.SourceType, SourceRef: input.SourceRef, SourceSessionID: input.SourceSessionID, SourceRunID: input.SourceRunID, Fingerprint: fmt.Sprintf("%x", fingerprint)}
		if err := tx.Create(&record).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *EvaluationService) UpdateSet(actor *Identity, id int64, in UpdateEvalSetInput) (*EvalSetView, error) {
	set, err := s.loadSet(id)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeProjectResource(actor, set.ProjectID, ResCases, ScopeWrite); err != nil {
		return nil, err
	}
	if in.Items != nil {
		if err := validateEvalItems(*in.Items); err != nil {
			return nil, err
		}
	}
	rubric := EvalRubric{}
	if in.Rubric != nil {
		rubric, err = normalizeEvalRubric(*in.Rubric)
		if err != nil {
			return nil, err
		}
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&set).Select("current_version").First(&set).Error; err != nil {
			return err
		}
		updates := map[string]any{}
		if in.Name != nil {
			if strings.TrimSpace(*in.Name) == "" {
				return ErrInvalidArgument
			}
			updates["name"] = strings.TrimSpace(*in.Name)
		}
		if in.Description != nil {
			updates["description"] = strings.TrimSpace(*in.Description)
		}
		if in.Rubric != nil {
			encoded, _ := json.Marshal(rubric)
			updates["rubric_json"] = string(encoded)
		}
		if err := tx.Model(&store.EvalSet{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		if in.Items != nil {
			if err := tx.Where("eval_set_id = ? AND version = 0", id).Delete(&store.EvalItem{}).Error; err != nil {
				return err
			}
			return insertEvalItems(tx, id, 0, *in.Items)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetSet(actor, id)
}

func (s *EvaluationService) PublishSetVersion(actor *Identity, id int64) (*store.EvalSetVersion, error) {
	set, err := s.loadSet(id)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeProjectResource(actor, set.ProjectID, ResCases, ScopeWrite); err != nil {
		return nil, err
	}
	var items []store.EvalItem
	if err := s.db.Where("eval_set_id = ? AND version = 0", id).Order("ordinal").Find(&items).Error; err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, ErrInvalidArgument
	}
	var published store.EvalSetVersion
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&set).Select("current_version").First(&set).Error; err != nil {
			return err
		}
		published = store.EvalSetVersion{EvalSetID: id, Version: set.CurrentVersion + 1, ItemCount: len(items), RubricJSON: set.RubricJSON, SourceSnapshotJSON: `{}`, CreatedBy: actor.UserID}
		if err := tx.Create(&published).Error; err != nil {
			return err
		}
		for _, item := range items {
			copyItem := item
			copyItem.ID = 0
			copyItem.Version = published.Version
			if err := tx.Create(&copyItem).Error; err != nil {
				return err
			}
		}
		return tx.Model(&store.EvalSet{}).Where("id = ?", id).Updates(map[string]any{"current_version": published.Version}).Error
	})
	if err != nil {
		return nil, err
	}
	return &published, nil
}

func (s *EvaluationService) GetSet(actor *Identity, id int64, versions ...int) (*EvalSetView, error) {
	set, err := s.loadSet(id)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeProjectResource(actor, set.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	version := 0
	if len(versions) > 0 {
		version = versions[0]
	}
	var items []store.EvalItem
	if err := s.db.Where("eval_set_id = ? AND version = ?", id, version).Order("ordinal").Find(&items).Error; err != nil {
		return nil, err
	}
	set.ItemCount = len(items)
	rubric := EvalRubric{}
	rubricJSON := set.RubricJSON
	if version > 0 {
		var published store.EvalSetVersion
		if err := s.db.Where("eval_set_id = ? AND version = ?", id, version).First(&published).Error; err != nil {
			return nil, evalNotFound(err)
		}
		rubricJSON = published.RubricJSON
	}
	if err := json.Unmarshal([]byte(rubricJSON), &rubric); err != nil {
		return nil, err
	}
	return &EvalSetView{Set: *set, Items: items, Rubric: rubric}, nil
}

func (s *EvaluationService) ImportCases(actor *Identity, in CreateEvalSetInput, caseIDs []int64) (*EvalSetView, error) {
	if len(caseIDs) == 0 {
		return nil, ErrInvalidArgument
	}
	var cases []store.TestCase
	if err := s.db.Where("project_id = ? AND id IN ?", in.ProjectID, caseIDs).Find(&cases).Error; err != nil {
		return nil, err
	}
	if len(cases) != len(caseIDs) {
		return nil, ErrNotFound
	}
	in.Source = "test_cases"
	in.Items = make([]EvalItemInput, 0, len(cases))
	for _, testCase := range cases {
		expected := make([]string, 0, len(testCase.Steps))
		for _, step := range testCase.Steps {
			expected = append(expected, step.Expected)
		}
		in.Items = append(in.Items, EvalItemInput{
			Query:    strings.TrimSpace(testCase.Title + "\n" + testCase.Precondition),
			Expected: strings.Join(expected, "\n"), Context: testCase.Requirement,
			Tags: []string(testCase.Tags), SourceType: "case", SourceRef: testCase.CaseNo,
		})
	}
	return s.CreateSet(actor, in)
}

func (s *EvaluationService) ListSets(actor *Identity, projectID int64, search, source string) ([]store.EvalSet, error) {
	if err := s.authorizeProjectResource(actor, projectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	var sets []store.EvalSet
	query := s.db.Where("project_id = ?", projectID).Order("updated_at DESC")
	if source != "" {
		query = query.Where("source = ?", source)
	}
	if search != "" {
		query = query.Where("name LIKE ?", "%"+search+"%")
	}
	if err := query.Find(&sets).Error; err != nil {
		return nil, err
	}
	if len(sets) == 0 {
		return sets, nil
	}
	setIDs := make([]int64, 0, len(sets))
	for _, set := range sets {
		setIDs = append(setIDs, set.ID)
	}
	var counts []struct {
		EvalSetID int64
		ItemCount int
	}
	if err := s.db.Model(&store.EvalItem{}).Select("eval_set_id, COUNT(*) AS item_count").Where("eval_set_id IN ? AND version = 0", setIDs).Group("eval_set_id").Scan(&counts).Error; err != nil {
		return nil, err
	}
	countBySet := make(map[int64]int, len(counts))
	for _, count := range counts {
		countBySet[count.EvalSetID] = count.ItemCount
	}
	for index := range sets {
		sets[index].ItemCount = countBySet[sets[index].ID]
	}
	return sets, nil
}

func (s *EvaluationService) ListSetVersions(actor *Identity, id int64) ([]store.EvalSetVersion, error) {
	set, err := s.loadSet(id)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeProjectResource(actor, set.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	var versions []store.EvalSetVersion
	return versions, s.db.Where("eval_set_id = ?", id).Order("version DESC").Find(&versions).Error
}

func (s *EvaluationService) loadSet(id int64) (*store.EvalSet, error) {
	var set store.EvalSet
	if err := s.db.First(&set, id).Error; err != nil {
		return nil, evalNotFound(err)
	}
	return &set, nil
}

func (s *EvaluationService) authorizeProjectResource(actor *Identity, projectID int64, resource, action string) error {
	return authorizeProjectResource(s.db, actor, projectID, resource, action)
}

func evalNotFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	return err
}

// EvalRunFilter selects only real runs; sampling is deterministic for a seed.
type EvalRunFilter struct {
	ProjectID  int64      `json:"project_id"`
	AgentID    *int64     `json:"agent_id"`
	Task       string     `json:"task"`
	Result     string     `json:"result"`
	From       *time.Time `json:"from"`
	To         *time.Time `json:"to"`
	RunIDs     []int64    `json:"run_ids"`
	Limit      int        `json:"limit"`
	SampleRate float64    `json:"sample_rate"`
	SampleSeed string     `json:"sample_seed"`
}

type EvalRunCandidate struct {
	Run       store.AgentRun `json:"run"`
	SessionID int64          `json:"session_id"`
	AgentID   int64          `json:"agent_id"`
	AgentName string         `json:"agent_name"`
	Task      string         `json:"task"`
	Output    string         `json:"output"`
}

func (s *EvaluationService) ListRunCandidates(actor *Identity, filter EvalRunFilter) ([]EvalRunCandidate, error) {
	if err := s.authorizeProjectResource(actor, filter.ProjectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	var runs []store.AgentRun
	query := s.db.Model(&store.AgentRun{}).Joins("JOIN agent_sessions ON agent_sessions.id = agent_runs.session_id").Joins("JOIN agents ON agents.id = agent_sessions.agent_id").Where("agent_sessions.project_id = ?", filter.ProjectID).Order("agent_runs.created_at DESC")
	if filter.AgentID != nil {
		query = query.Where("agent_sessions.agent_id = ?", *filter.AgentID)
	}
	if filter.Result != "" {
		query = query.Where("agent_runs.status = ?", filter.Result)
	}
	if filter.From != nil {
		query = query.Where("agent_runs.created_at >= ?", *filter.From)
	}
	if filter.To != nil {
		query = query.Where("agent_runs.created_at <= ?", *filter.To)
	}
	if len(filter.RunIDs) > 0 {
		query = query.Where("agent_runs.id IN ?", filter.RunIDs)
	}
	if err := query.Find(&runs).Error; err != nil {
		return nil, err
	}
	candidates := make([]EvalRunCandidate, 0, len(runs))
	for _, run := range runs {
		if filter.SampleRate > 0 && filter.SampleRate < 1 && evalSampleBucket(filter.SampleSeed, run.ID) >= filter.SampleRate {
			continue
		}
		var session store.AgentSession
		if err := s.db.First(&session, run.SessionID).Error; err != nil {
			return nil, err
		}
		var agent store.Agent
		if err := s.db.First(&agent, session.AgentID).Error; err != nil {
			return nil, err
		}
		task := run.InputJSON
		output := s.runOutput(run.ID)
		if filter.Task != "" && !strings.Contains(strings.ToLower(task+" "+output), strings.ToLower(filter.Task)) {
			continue
		}
		candidates = append(candidates, EvalRunCandidate{Run: run, SessionID: session.ID, AgentID: agent.ID, AgentName: agent.Name, Task: task, Output: output})
		if filter.Limit > 0 && len(candidates) >= filter.Limit {
			break
		}
	}
	return candidates, nil
}

func evalSampleBucket(seed string, id int64) float64 {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(seed + ":" + strconv.FormatInt(id, 10)))
	return float64(hash.Sum64()%10000) / 10000
}

func (s *EvaluationService) ImportRuns(actor *Identity, in CreateEvalSetInput, filter EvalRunFilter) (*EvalSetView, error) {
	filter.ProjectID = in.ProjectID
	candidates, err := s.ListRunCandidates(actor, filter)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, ErrInvalidArgument
	}
	in.Source = "run_records"
	if filter.SampleRate > 0 && filter.SampleRate < 1 {
		in.Source = "online_sampling"
	}
	in.Items = make([]EvalItemInput, 0, len(candidates))
	for _, candidate := range candidates {
		runID, sessionID := candidate.Run.ID, candidate.SessionID
		in.Items = append(in.Items, EvalItemInput{Query: candidate.Task, Context: candidate.Output, Tags: []string{"real_run"}, SourceType: in.Source, SourceRef: fmt.Sprintf("agent_run:%d", runID), SourceRunID: &runID, SourceSessionID: &sessionID})
	}
	return s.CreateSet(actor, in)
}

func (s *EvaluationService) runOutput(runID int64) string {
	var events []store.AgentEvent
	if err := s.db.Where("run_id = ? AND type = ?", runID, "assistant.message").Order("seq").Find(&events).Error; err != nil {
		return ""
	}
	var output strings.Builder
	for _, event := range events {
		var payload map[string]any
		if json.Unmarshal([]byte(event.PayloadJSON), &payload) != nil {
			continue
		}
		for _, key := range []string{"content", "text", "output"} {
			if text, ok := payload[key].(string); ok {
				output.WriteString(text)
			}
		}
	}
	return output.String()
}

func (s *EvaluationService) sortedItems(setID int64, version int) ([]store.EvalItem, error) {
	var items []store.EvalItem
	return items, s.db.Where("eval_set_id = ? AND version = ?", setID, version).Order("ordinal").Find(&items).Error
}
