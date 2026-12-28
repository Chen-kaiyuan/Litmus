package service

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type SkillMarketEntryInfo struct {
	ID            int64                    `json:"id"`
	Slug          string                   `json:"slug"`
	Name          string                   `json:"name"`
	Publisher     string                   `json:"publisher"`
	Description   string                   `json:"description"`
	Permissions   []string                 `json:"permissions"`
	LatestVersion int                      `json:"latestVersion"`
	CreatedAt     time.Time                `json:"createdAt"`
	UpdatedAt     time.Time                `json:"updatedAt"`
	Versions      []SkillMarketVersionInfo `json:"versions,omitempty"`
}

type SkillMarketVersionInfo struct {
	ID          int64       `json:"id"`
	EntryID     int64       `json:"entryId"`
	Version     int         `json:"version"`
	Changelog   string      `json:"changelog"`
	ContentMD   string      `json:"contentMd"`
	Files       []SkillFile `json:"files"`
	Permissions []string    `json:"permissions"`
	CreatedAt   time.Time   `json:"createdAt"`
}

func (s *SkillsService) ListSkillMarket(actor *Identity, projectID int64, query string) ([]SkillMarketEntryInfo, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	q := s.db.Model(&store.SkillMarketEntry{})
	if search := strings.TrimSpace(query); search != "" {
		like := "%" + strings.ToLower(search) + "%"
		q = q.Where("(LOWER(name) LIKE ? OR LOWER(description) LIKE ? OR LOWER(publisher) LIKE ?)", like, like, like)
	}
	var rows []store.SkillMarketEntry
	if err := q.Order("name ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]SkillMarketEntryInfo, 0, len(rows))
	for _, row := range rows {
		items = append(items, skillMarketEntryInfoFromModel(row))
	}
	return items, nil
}

func (s *SkillsService) GetSkillMarketEntry(actor *Identity, projectID, entryID int64) (*SkillMarketEntryInfo, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	entry, err := s.findMarketEntry(entryID)
	if err != nil {
		return nil, err
	}
	var rows []store.SkillMarketVersion
	if err := s.db.Where("entry_id = ?", entryID).Order("version ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	info := skillMarketEntryInfoFromModel(*entry)
	info.Versions = make([]SkillMarketVersionInfo, 0, len(rows))
	for _, row := range rows {
		version, err := skillMarketVersionInfoFromModel(*entry, row)
		if err != nil {
			return nil, err
		}
		info.Versions = append(info.Versions, *version)
	}
	return &info, nil
}

func (s *SkillsService) GetSkillMarketVersion(actor *Identity, projectID, entryID int64, version int) (*SkillMarketVersionInfo, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	entry, row, err := s.findMarketVersion(entryID, version)
	if err != nil {
		return nil, err
	}
	return skillMarketVersionInfoFromModel(*entry, *row)
}

func (s *SkillsService) InstallSkillMarket(actor *Identity, projectID, entryID int64, version int) (*SkillInfo, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeWrite); err != nil {
		return nil, err
	}
	entry, marketVersion, err := s.findMarketVersion(entryID, version)
	if err != nil {
		return nil, err
	}
	files, err := unmarshalSkillFiles(marketVersion.FilesJSON)
	if err != nil {
		return nil, err
	}
	if err := validateSkillPackage(entry.Name, entry.Description, "market", marketVersion.ContentMD, files); err != nil {
		return nil, err
	}
	var result store.Skill
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var skill store.Skill
		findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("project_id = ? AND market_entry_id = ?", projectID, entryID).Take(&skill).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			skill = store.Skill{
				ID: store.NewID(), ProjectID: projectID, Name: entry.Name, Description: entry.Description,
				Origin: "market", From: marketSource(entryID, marketVersion.Version), CurrentVersion: 1,
				MarketEntryID: &entry.ID, MarketVersion: marketVersion.Version, CreatedBy: actor.UserID,
			}
			if err := tx.Create(&skill).Error; err != nil {
				return mapSkillWriteError(err)
			}
			row := store.SkillVersion{ID: store.NewID(), SkillID: skill.ID, Version: 1, ContentMD: marketVersion.ContentMD, FilesJSON: marketVersion.FilesJSON, CreatedBy: actor.UserID}
			if err := tx.Create(&row).Error; err != nil {
				return mapSkillWriteError(err)
			}
			result = skill
			return nil
		}
		if findErr != nil {
			return findErr
		}
		if marketVersion.Version <= skill.MarketVersion {
			return fmt.Errorf("%w: market version %d is already installed or newer", ErrConflict, skill.MarketVersion)
		}
		row := store.SkillVersion{
			ID: store.NewID(), SkillID: skill.ID, Version: skill.CurrentVersion + 1,
			ContentMD: marketVersion.ContentMD, FilesJSON: marketVersion.FilesJSON, CreatedBy: actor.UserID,
		}
		if err := tx.Create(&row).Error; err != nil {
			return mapSkillWriteError(err)
		}
		updates := map[string]any{
			"current_version": row.Version, "market_version": marketVersion.Version,
			"origin": "market", "from": marketSource(entryID, marketVersion.Version),
			"description": entry.Description, "updated_at": time.Now().UTC(),
		}
		if err := tx.Model(&store.Skill{}).Where("id = ? AND project_id = ?", skill.ID, projectID).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Where("id = ? AND project_id = ?", skill.ID, projectID).Take(&result).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	info := skillInfoFromModel(result)
	return &info, nil
}

func (s *SkillsService) findMarketEntry(entryID int64) (*store.SkillMarketEntry, error) {
	if entryID <= 0 {
		return nil, fmt.Errorf("%w: invalid market entry id", ErrInvalidArgument)
	}
	var entry store.SkillMarketEntry
	if err := s.db.Where("id = ?", entryID).Take(&entry).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: market entry", ErrNotFound)
		}
		return nil, err
	}
	return &entry, nil
}

func (s *SkillsService) findMarketVersion(entryID int64, version int) (*store.SkillMarketEntry, *store.SkillMarketVersion, error) {
	entry, err := s.findMarketEntry(entryID)
	if err != nil {
		return nil, nil, err
	}
	if version == 0 {
		version = entry.LatestVersion
	}
	if version < 1 {
		return nil, nil, fmt.Errorf("%w: invalid market version", ErrInvalidArgument)
	}
	var row store.SkillMarketVersion
	if err := s.db.Where("entry_id = ? AND version = ?", entryID, version).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, fmt.Errorf("%w: market version", ErrNotFound)
		}
		return nil, nil, err
	}
	return entry, &row, nil
}

func skillMarketEntryInfoFromModel(row store.SkillMarketEntry) SkillMarketEntryInfo {
	return SkillMarketEntryInfo{
		ID: row.ID, Slug: row.Slug, Name: row.Name, Publisher: row.Publisher, Description: row.Description,
		Permissions: append([]string(nil), row.Permissions...), LatestVersion: row.LatestVersion,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func skillMarketVersionInfoFromModel(entry store.SkillMarketEntry, row store.SkillMarketVersion) (*SkillMarketVersionInfo, error) {
	files, err := unmarshalSkillFiles(row.FilesJSON)
	if err != nil {
		return nil, err
	}
	return &SkillMarketVersionInfo{
		ID: row.ID, EntryID: row.EntryID, Version: row.Version, Changelog: row.Changelog,
		ContentMD: row.ContentMD, Files: files, Permissions: append([]string(nil), entry.Permissions...), CreatedAt: row.CreatedAt,
	}, nil
}

func marketSource(entryID int64, version int) string {
	return "market:" + strconv.FormatInt(entryID, 10) + "@v" + strconv.Itoa(version)
}
