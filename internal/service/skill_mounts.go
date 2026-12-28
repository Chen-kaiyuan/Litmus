package service

import (
	"errors"
	"fmt"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"gorm.io/gorm"
)

type SkillMountInfo struct {
	ID           int64     `json:"id"`
	ProjectID    int64     `json:"projectId"`
	AgentID      int64     `json:"agentId"`
	AgentName    string    `json:"agentName"`
	SkillID      int64     `json:"skillId"`
	SkillName    string    `json:"skillName"`
	SkillVersion int       `json:"skillVersion"`
	CreatedBy    int64     `json:"createdBy"`
	CreatedAt    time.Time `json:"createdAt"`
}

func (s *SkillsService) MountSkill(actor *Identity, projectID, agentID, skillID int64) (*SkillMountInfo, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeWrite); err != nil {
		return nil, err
	}
	if agentID <= 0 || skillID <= 0 {
		return nil, fmt.Errorf("%w: invalid agent or skill id", ErrInvalidArgument)
	}
	var agent store.Agent
	if err := s.db.Where("id = ? AND project_id = ?", agentID, projectID).Take(&agent).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: agent", ErrNotFound)
		}
		return nil, err
	}
	skill, err := s.findSkill(projectID, skillID)
	if err != nil {
		return nil, err
	}
	row := store.AgentSkillMount{ID: store.NewID(), ProjectID: projectID, AgentID: agentID, SkillID: skillID, CreatedBy: actor.UserID}
	if err := s.db.Create(&row).Error; err != nil {
		return nil, mapSkillWriteError(err)
	}
	return &SkillMountInfo{
		ID: row.ID, ProjectID: projectID, AgentID: agentID, AgentName: agent.Name,
		SkillID: skillID, SkillName: skill.Name, SkillVersion: skill.CurrentVersion,
		CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt,
	}, nil
}

func (s *SkillsService) UnmountSkill(actor *Identity, projectID, agentID, skillID int64) error {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeWrite); err != nil {
		return err
	}
	result := s.db.Where("project_id = ? AND agent_id = ? AND skill_id = ?", projectID, agentID, skillID).Delete(&store.AgentSkillMount{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("%w: skill mount", ErrNotFound)
	}
	return nil
}

func (s *SkillsService) ListSkillMounts(actor *Identity, projectID int64) ([]SkillMountInfo, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeRead); err != nil {
		return nil, err
	}
	var rows []store.AgentSkillMount
	if err := s.db.Where("project_id = ?", projectID).Order("agent_id ASC, skill_id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	var agents []store.Agent
	if err := s.db.Select("id", "name").Where("project_id = ?", projectID).Find(&agents).Error; err != nil {
		return nil, err
	}
	var skills []store.Skill
	if err := s.db.Select("id", "name", "current_version").Where("project_id = ?", projectID).Find(&skills).Error; err != nil {
		return nil, err
	}
	agentNames := map[int64]string{}
	for _, agent := range agents {
		agentNames[agent.ID] = agent.Name
	}
	skillNames := map[int64]string{}
	skillVersions := map[int64]int{}
	for _, skill := range skills {
		skillNames[skill.ID] = skill.Name
		skillVersions[skill.ID] = skill.CurrentVersion
	}
	items := make([]SkillMountInfo, 0, len(rows))
	for _, row := range rows {
		items = append(items, SkillMountInfo{
			ID: row.ID, ProjectID: row.ProjectID, AgentID: row.AgentID, AgentName: agentNames[row.AgentID],
			SkillID: row.SkillID, SkillName: skillNames[row.SkillID], SkillVersion: skillVersions[row.SkillID],
			CreatedBy: row.CreatedBy, CreatedAt: row.CreatedAt,
		})
	}
	return items, nil
}
