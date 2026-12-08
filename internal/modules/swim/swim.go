// Package swim is swim lessons, an industry module for a swim school
// (the swim school build, Nicky, 2026-12-07: "Let's start with her swim
// school").
//
// A swim school teaches by level. The business sets up its programme: an
// ordered list of levels, each with an ordered list of skills a swimmer
// must show before moving up, and the most swimmers one instructor may
// teach at that level (its ratio, which the classes module's capacity can
// follow).
//
// A swimmer is a customer (the customers module holds the name and the
// contact details; this module holds ids only). Most swimmers are
// children, so a swimmer names the customers who act for them, their
// guardians, by id. The customers module has no such link yet (the phone
// design's C2 gap); until it does, the link lives here and only here.
//
// Instructors mark skills (not yet, working on it, achieved). Marks are
// never changed or removed: a new mark is added, and the latest per skill
// is the swimmer's progress. When every active skill of a swimmer's level
// is achieved, staff move the swimmer up to the next active level; an
// administrator may also place a swimmer at any level (a new swimmer's
// first assessment). Both are kept as moves, never removed.
//
// A guardian's progress report (GuardianReport) takes no staff actor: it
// is the read the customer portal and the phone's customer door will
// call once core gives them the guardian's signed-in customer id.
//
// Nothing here is health information: medical notes (asthma, ear tubes)
// belong in the forms module's intake, not in this module.
package swim

import (
	"time"

	"newmill-platform/internal/phiguard"
)

// The module's name and the key of the service it provides.
const (
	ModuleName  = "swim"
	ServiceName = "swim" // *Service
)

// CodeConflict is a stale version; CodeNotReady is a move up before every
// skill of the level is achieved, or from the top level. Both HTTP 409.
const (
	CodeConflict phiguard.Code = "conflict"
	CodeNotReady phiguard.Code = "not_ready"
)

var (
	ErrForbidden error = &phiguard.ClientError{Code: phiguard.ErrForbidden}
	ErrNotFound  error = &phiguard.ClientError{Code: phiguard.ErrNotFound}
	ErrInvalid   error = &phiguard.ClientError{Code: phiguard.ErrInvalid}
	ErrInternal  error = &phiguard.ClientError{Code: phiguard.ErrInternal}
	ErrConflict  error = &phiguard.ClientError{Code: CodeConflict}
	ErrNotReady  error = &phiguard.ClientError{Code: CodeNotReady}
)

// Limits.
const (
	MaxLevels    = 40
	MaxSkills    = 30 // per level
	MaxNameRunes = 80
	MaxRatio     = 20
	MaxGuardians = 4
)

// Marks an instructor gives a skill.
const (
	MarkNotYet   = "not_yet"
	MarkWorking  = "working"
	MarkAchieved = "achieved"
)

// ValidMark reports whether m is one of the marks.
func ValidMark(m string) bool {
	return m == MarkNotYet || m == MarkWorking || m == MarkAchieved
}

// Move kinds.
const (
	MovePlaced = "placed" // an administrator set the level
	MoveUp     = "up"     // every skill achieved; the next level
)

// Skill is one thing a swimmer shows at a level.
type Skill struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

// Level is one step of the programme. Its skills are in teaching order.
type Level struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Ratio  int     `json:"ratio"` // swimmers per instructor; 0 for not set
	Active bool    `json:"active"`
	Skills []Skill `json:"skills"`
}

// Programme is the business's levels, lowest first. A level or skill left
// out of a save is kept, inactive: marks and moves still name it.
type Programme struct {
	Levels    []Level    `json:"levels"`
	Version   int        `json:"version"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// Swimmer is a customer taking lessons: ids only.
type Swimmer struct {
	CustomerID string     `json:"customer_id"`
	LevelID    string     `json:"level_id"`
	Guardians  []string   `json:"guardians"` // customer ids
	Version    int        `json:"version"`
	UpdatedBy  string     `json:"updated_by,omitempty"`
	UpdatedAt  *time.Time `json:"updated_at,omitempty"`
}

// Mark is one assessment of one skill.
type Mark struct {
	ID         string    `json:"id"`
	CustomerID string    `json:"customer_id"`
	SkillID    string    `json:"skill_id"`
	Mark       string    `json:"mark"`
	By         string    `json:"by"`
	At         time.Time `json:"at"`
}

// Move is a change of level.
type Move struct {
	ID         string    `json:"id"`
	CustomerID string    `json:"customer_id"`
	Kind       string    `json:"kind"`
	FromLevel  string    `json:"from_level,omitempty"`
	ToLevel    string    `json:"to_level"`
	By         string    `json:"by"`
	At         time.Time `json:"at"`
}

// SkillProgress is a skill of the swimmer's level and its latest mark
// ("" when none).
type SkillProgress struct {
	SkillID string     `json:"skill_id"`
	Name    string     `json:"name"`
	Mark    string     `json:"mark"`
	At      *time.Time `json:"at,omitempty"`
}

// Progress is a swimmer's report: the level, each active skill's latest
// mark, whether the swimmer may move up, and the moves so far.
type Progress struct {
	Swimmer   Swimmer         `json:"swimmer"`
	LevelName string          `json:"level_name"`
	Skills    []SkillProgress `json:"skills"`
	Ready     bool            `json:"ready"`
	NextLevel string          `json:"next_level,omitempty"`
	Moves     []Move          `json:"moves"`
}
