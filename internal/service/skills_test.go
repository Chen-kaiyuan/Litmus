package service

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"gorm.io/gorm"
)

type skillServiceFixture struct {
	db           *gorm.DB
	svc          *SkillsService
	knowledge    *KnowledgeService
	user         store.User
	project      store.Project
	otherProject store.Project
	actor        *Identity
}

func newSkillServiceFixture(t *testing.T) *skillServiceFixture {
	t.Helper()
	db := newTestDB(t)
	user := store.User{Username: "skill-admin", PasswordHash: "x", DisplayName: "Skill Admin", IsAdmin: true}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	project := store.Project{Name: "Skill Project", Code: "SKILL", CreatedBy: user.ID}
	otherProject := store.Project{Name: "Other Project", Code: "OTHER", CreatedBy: user.ID}
	for _, row := range []*store.Project{&project, &otherProject} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	return &skillServiceFixture{
		db: db, svc: NewSkillsService(db), knowledge: NewKnowledgeService(db), user: user,
		project: project, otherProject: otherProject,
		actor: &Identity{UserID: user.ID, IsAdmin: true, Source: SourceWeb},
	}
}

func TestSkillVersionsAreImmutableAndDownloadable(t *testing.T) {
	f := newSkillServiceFixture(t)
	created, err := f.svc.CreateSkill(f.actor, f.project.ID, SkillInput{
		Name: "需求评审", Description: "检查需求", ContentMD: "# Review\n\n- [ ] scope\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == 0 || created.CurrentVersion != 1 || created.Origin != "manual" {
		t.Fatalf("创建投影异常: %+v", created)
	}
	if _, err := f.svc.CreateSkill(f.actor, f.project.ID, SkillInput{Name: "需求评审", ContentMD: "duplicate"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("项目内重名 err=%v, want ErrConflict", err)
	}

	v2, err := f.svc.CreateSkillVersion(f.actor, f.project.ID, created.ID, SkillVersionInput{ContentMD: "# Review\n\n- [ ] scope\n- [ ] risk\n"})
	if err != nil {
		t.Fatal(err)
	}
	if v2.Version != 2 || v2.SkillID != created.ID {
		t.Fatalf("新版本异常: %+v", v2)
	}
	v1, err := f.svc.GetSkillVersion(f.actor, f.project.ID, created.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if v1.ContentMD != "# Review\n\n- [ ] scope\n" {
		t.Fatalf("v1 被新版本改写: %q", v1.ContentMD)
	}
	current, err := f.svc.GetSkill(f.actor, f.project.ID, created.ID)
	if err != nil || current.CurrentVersion != 2 {
		t.Fatalf("当前版本 = %+v, err=%v", current, err)
	}
	versions, err := f.svc.ListSkillVersions(f.actor, f.project.ID, created.ID)
	if err != nil || len(versions) != 2 || versions[0].Version != 1 || versions[1].Version != 2 {
		t.Fatalf("版本列表 = %+v, err=%v", versions, err)
	}

	diff, err := f.svc.DiffSkillVersions(f.actor, f.project.ID, created.ID, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	var added, removed int
	for _, line := range diff.Lines {
		switch line.Type {
		case "add":
			added++
		case "remove":
			removed++
		}
	}
	if added != 1 || removed != 0 {
		t.Fatalf("diff 应只新增 risk 行: %+v", diff.Lines)
	}

	download, err := f.svc.DownloadSkillVersion(f.actor, f.project.ID, created.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(download.FileName, "-v1.md") || string(download.Data) != v1.ContentMD || download.ContentType != "text/markdown; charset=utf-8" {
		t.Fatalf("下载异常: name=%q type=%q data=%q", download.FileName, download.ContentType, download.Data)
	}
	if _, err := f.svc.GetSkill(f.actor, f.project.ID, created.ID+1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在 Skill err=%v", err)
	}
	if _, err := f.svc.GetSkillVersion(f.actor, f.project.ID, created.ID, 99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在版本 err=%v", err)
	}
}

func TestSkillPackageLimitsReturnUnprocessable(t *testing.T) {
	f := newSkillServiceFixture(t)
	files := make([]SkillFile, maxSkillFiles)
	for i := range files {
		files[i] = SkillFile{Path: fmt.Sprintf("docs/%03d.md", i), Content: "x"}
	}
	if _, err := f.svc.CreateSkill(f.actor, f.project.ID, SkillInput{Name: "too-many", ContentMD: "x", Files: files}); !errors.Is(err, ErrUnprocessable) {
		t.Fatalf("201 个文件 err=%v, want ErrUnprocessable", err)
	}
	if _, err := f.svc.CreateSkill(f.actor, f.project.ID, SkillInput{Name: "too-large", ContentMD: strings.Repeat("a", maxSkillContentBytes+1)}); !errors.Is(err, ErrUnprocessable) {
		t.Fatalf("20MiB+1 err=%v, want ErrUnprocessable", err)
	}
	if _, err := f.svc.CreateSkill(f.actor, f.project.ID, SkillInput{Name: "bad-path", ContentMD: "x", Files: []SkillFile{{Path: "../secret", Content: "x"}}}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("附加文件路径穿越 err=%v, want ErrInvalidArgument", err)
	}
}

func TestSkillPackageDownloadIncludesExtraFiles(t *testing.T) {
	f := newSkillServiceFixture(t)
	created, err := f.svc.CreateSkill(f.actor, f.project.ID, SkillInput{
		Name: "package", ContentMD: "# Package", Files: []SkillFile{{Path: "references/checklist.md", Content: "- [ ] one\n"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	download, err := f.svc.DownloadSkillVersion(f.actor, f.project.ID, created.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(download.FileName, "-v1.zip") || download.ContentType != "application/zip" {
		t.Fatalf("包下载异常: %+v", download)
	}
	reader, err := zip.NewReader(bytes.NewReader(download.Data), int64(len(download.Data)))
	if err != nil {
		t.Fatal(err)
	}
	contents := map[string]string{}
	for _, file := range reader.File {
		rc, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		contents[file.Name] = string(data)
	}
	if contents["SKILL.md"] != "# Package" || contents["references/checklist.md"] != "- [ ] one\n" {
		t.Fatalf("ZIP 内容异常: %+v", contents)
	}
}

func TestSkillAuthorizationAndProjectIsolation(t *testing.T) {
	f := newSkillServiceFixture(t)
	created, err := f.svc.CreateSkill(f.actor, f.project.ID, SkillInput{Name: "private", ContentMD: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ListSkills(nil, f.project.ID, "", ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("nil identity err=%v", err)
	}
	readOnly := &Identity{UserID: f.user.ID, Source: SourceWeb, JobRolePermissions: []string{"cases:read"}}
	if _, err := f.svc.CreateSkill(readOnly, f.project.ID, SkillInput{Name: "forbidden", ContentMD: "x"}); !errors.Is(err, ErrIdentityForbidden) {
		t.Fatalf("cases:read 创建 err=%v", err)
	}
	pat := &Identity{UserID: f.user.ID, IsAdmin: true, Source: SourceAPI, Scopes: []string{"cases:read"}}
	if _, err := f.svc.CreateSkillVersion(pat, f.project.ID, created.ID, SkillVersionInput{ContentMD: "v2"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("PAT 缺 cases:write err=%v", err)
	}

	var wrongProjectSkill store.Skill
	if err := f.db.Where("id = ?", created.ID).Take(&wrongProjectSkill).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&wrongProjectSkill).Update("project_id", f.otherProject.ID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.GetSkill(f.actor, f.project.ID, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("旧项目路径应隐藏跨项目 Skill, err=%v", err)
	}
	if _, err := f.svc.CreateSkillVersion(f.actor, f.project.ID, created.ID, SkillVersionInput{ContentMD: "wrong project"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("跨项目写版本 err=%v", err)
	}
	if _, err := f.svc.ListSkills(f.actor, f.project.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	items, err := f.svc.ListSkills(f.actor, f.project.ID, "", "")
	if err != nil || len(items) != 0 {
		t.Fatalf("跨项目数据泄漏: items=%+v err=%v", items, err)
	}
}

func TestKnowledgeSkillDistillation(t *testing.T) {
	f := newSkillServiceFixture(t)
	var lines []string
	for i := 1; i <= 12; i++ {
		lines = append(lines, "## Requirement "+strconv.Itoa(i), "Acceptance criterion "+strconv.Itoa(i))
	}
	doc, err := f.knowledge.CreateKnowledgeDoc(f.actor, f.project.ID, DocInput{Title: "Checkout PRD", ContentMd: strings.Join(lines, "\n")})
	if err != nil {
		t.Fatal(err)
	}
	draft, err := f.svc.DistillSkillPreview(f.actor, doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if draft.DocumentID != doc.ID || draft.Name != "Checkout PRD" || len(draft.Checklist) == 0 || len(draft.Checklist) > 8 {
		t.Fatalf("提炼骨架异常: %+v", draft)
	}
	if strings.Count(draft.ContentMD, "- [ ]") != len(draft.Checklist) {
		t.Fatalf("正文与骨架不一致: %+v", draft)
	}

	created, err := f.svc.CreateSkillFromKnowledge(f.actor, f.project.ID, KnowledgeSkillInput{
		DocumentID: doc.ID, Name: "Checkout Review", Description: "Edited", ContentMD: "# Edited\n\n- [ ] custom\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Origin != "knowledge" || created.SourceDocumentID == nil || *created.SourceDocumentID != doc.ID ||
		created.From != "knowledge:"+strconv.FormatInt(doc.ID, 10) || created.CurrentVersion != 1 {
		t.Fatalf("知识来源未记录: %+v", created)
	}
	version, err := f.svc.GetSkillVersion(f.actor, f.project.ID, created.ID, 1)
	if err != nil || !strings.Contains(version.ContentMD, "custom") {
		t.Fatalf("保存正文异常: %+v err=%v", version, err)
	}

	otherDoc, err := f.knowledge.CreateKnowledgeDoc(f.actor, f.otherProject.ID, DocInput{Title: "Other", ContentMd: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateSkillFromKnowledge(f.actor, f.project.ID, KnowledgeSkillInput{DocumentID: otherDoc.ID, Name: "stolen", ContentMD: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("跨项目提炼 err=%v", err)
	}
	wrongPermission := &Identity{UserID: f.user.ID, Source: SourceWeb, JobRolePermissions: []string{"cases:write"}}
	if _, err := f.svc.DistillSkillPreview(wrongPermission, doc.ID); !errors.Is(err, ErrIdentityForbidden) {
		t.Fatalf("缺 knowledge:write err=%v", err)
	}
}

func TestDistillChecklistMixedHeadingsAndNumberedLists(t *testing.T) {
	content := "# Scope\n\n1. Verify checkout\n2. Confirm rollback\n- Check totals\n"
	want := []string{"Scope", "Verify checkout", "Confirm rollback", "Check totals"}
	got := distillChecklist(content)
	if len(got) != len(want) {
		t.Fatalf("混合 Markdown 提炼 = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("混合 Markdown 提炼 = %#v, want %#v", got, want)
		}
	}
}

func TestSkillVersionTimestampIsStored(t *testing.T) {
	f := newSkillServiceFixture(t)
	before := time.Now().Add(-time.Second)
	created, err := f.svc.CreateSkill(f.actor, f.project.ID, SkillInput{Name: "timestamps", ContentMD: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if created.CreatedAt.Before(before) || created.UpdatedAt.Before(created.CreatedAt) {
		t.Fatalf("时间戳异常: %+v", created)
	}
}
