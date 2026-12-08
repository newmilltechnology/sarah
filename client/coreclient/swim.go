//go:build !assembly || m_swim

package coreclient

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// The swim lessons staff calls (/v1/swim/...). The server mounts them when
// it carries the swim module; when it does not, they answer 404. They
// carry ids, level and skill names and marks: a swimmer's name comes from
// the customers list.

// SwimSkill is one skill of a level.
type SwimSkill struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

// SwimLevel is one level of the programme.
type SwimLevel struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Ratio  int         `json:"ratio"`
	Active bool        `json:"active"`
	Skills []SwimSkill `json:"skills"`
}

// SwimProgramme is the school's levels, lowest first.
type SwimProgramme struct {
	Levels  []SwimLevel `json:"levels"`
	Version int         `json:"version"`
}

// Swimmer is a customer taking lessons.
type Swimmer struct {
	CustomerID string   `json:"customer_id"`
	LevelID    string   `json:"level_id"`
	Guardians  []string `json:"guardians"`
	Version    int      `json:"version"`
}

// SwimSkillProgress is a skill of the swimmer's level and its latest mark.
type SwimSkillProgress struct {
	SkillID string     `json:"skill_id"`
	Name    string     `json:"name"`
	Mark    string     `json:"mark"`
	At      *time.Time `json:"at,omitempty"`
}

// SwimMove is a change of level.
type SwimMove struct {
	Kind      string    `json:"kind"`
	FromLevel string    `json:"from_level,omitempty"`
	ToLevel   string    `json:"to_level"`
	At        time.Time `json:"at"`
}

// SwimProgress is a swimmer's report.
type SwimProgress struct {
	Swimmer   Swimmer             `json:"swimmer"`
	LevelName string              `json:"level_name"`
	Skills    []SwimSkillProgress `json:"skills"`
	Ready     bool                `json:"ready"`
	NextLevel string              `json:"next_level,omitempty"`
	Moves     []SwimMove          `json:"moves"`
}

// SwimProgramme reads the school's programme.
func (c *Client) SwimProgramme(ctx context.Context) (SwimProgramme, error) {
	var out SwimProgramme
	return out, c.call(ctx, http.MethodGet, "/v1/swim/programme", nil, nil, &out)
}

// SaveSwimProgramme replaces the active levels and skills; version is the
// one read. Levels and skills keep their ids.
func (c *Client) SaveSwimProgramme(ctx context.Context, version int, levels []SwimLevel) (SwimProgramme, error) {
	var out SwimProgramme
	in := struct {
		Version int         `json:"version"`
		Levels  []SwimLevel `json:"levels"`
	}{version, levels}
	return out, c.call(ctx, http.MethodPut, "/v1/swim/programme", in, nil, &out)
}

// Swimmers lists the school's swimmers.
func (c *Client) Swimmers(ctx context.Context) ([]Swimmer, error) {
	var out struct {
		Swimmers []Swimmer `json:"swimmers"`
	}
	return out.Swimmers, c.call(ctx, http.MethodGet, "/v1/swim/swimmers", nil, nil, &out)
}

// SaveSwimmer enrols a swimmer (version 0) or changes one.
func (c *Client) SaveSwimmer(ctx context.Context, customerID, levelID string, guardians []string, version int) error {
	if guardians == nil {
		guardians = []string{}
	}
	in := struct {
		CustomerID string   `json:"customer_id"`
		LevelID    string   `json:"level_id"`
		Guardians  []string `json:"guardians"`
		Version    int      `json:"version"`
	}{customerID, levelID, guardians, version}
	return c.call(ctx, http.MethodPost, "/v1/swim/swimmers", in, nil, nil)
}

// SwimProgress reads a swimmer's report.
func (c *Client) SwimProgress(ctx context.Context, customerID string) (SwimProgress, error) {
	var out SwimProgress
	return out, c.call(ctx, http.MethodGet, "/v1/swim/swimmers/"+url.PathEscape(customerID), nil, nil, &out)
}

// MarkSwimSkill records a mark on a skill of the swimmer's level.
func (c *Client) MarkSwimSkill(ctx context.Context, customerID, skillID, mark string) error {
	in := struct {
		SkillID string `json:"skill_id"`
		Mark    string `json:"mark"`
	}{skillID, mark}
	return c.call(ctx, http.MethodPost, "/v1/swim/swimmers/"+url.PathEscape(customerID)+"/marks", in, nil, nil)
}

// MoveSwimmerUp moves a ready swimmer to the next level.
func (c *Client) MoveSwimmerUp(ctx context.Context, customerID string, version int) error {
	in := struct {
		Version int `json:"version"`
	}{version}
	return c.call(ctx, http.MethodPost, "/v1/swim/swimmers/"+url.PathEscape(customerID)+"/move-up", in, nil, nil)
}
