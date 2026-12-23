// Package profiles provides scanning profile management for scanorama.
// It handles predefined and custom scanning configurations, port lists,
// and scanning methodologies for different use cases.
package profiles

import (
	"context"
	"fmt"
	"regexp"
	"slices"

	"github.com/anstrom/scanorama/internal/osfamily"

	"github.com/anstrom/scanorama/internal/db"
)

const (
	// Confidence scoring divisor for OS detection.
	confidenceScoringDivisor = 10
	// customFamilyBonus outweighs anything a built-in profile can score.
	customFamilyBonus = 1000
)

// Manager handles scan profile operations.
type Manager struct {
	catalog *db.ProfileCatalog
}

// NewManager creates a new profile manager.
func NewManager(database *db.DB) *Manager {
	return &Manager{
		catalog: db.NewProfileCatalog(database),
	}
}

// GetAll returns all scan profiles.
func (m *Manager) GetAll(ctx context.Context) ([]*db.ScanProfile, error) {
	return m.catalog.ListByPriority(ctx)
}

// GetByID returns a profile by ID.
func (m *Manager) GetByID(ctx context.Context, id string) (*db.ScanProfile, error) {
	return m.catalog.GetByID(ctx, id)
}

// GetByOSFamily returns profiles matching the OS family.
func (m *Manager) GetByOSFamily(ctx context.Context, osFamily string) ([]*db.ScanProfile, error) {
	return m.catalog.ListForOSFamily(ctx, osFamily)
}

// SelectBestProfile selects the best profile for a host based on OS information.
func (m *Manager) SelectBestProfile(ctx context.Context, host *db.Host) (*db.ScanProfile, error) {
	// Get OS fingerprint
	osInfo := host.GetOSFingerprint()

	var profiles []*db.ScanProfile
	var err error

	if osInfo != nil && osInfo.Family != "" {
		// Get profiles for the specific OS family
		profiles, err = m.GetByOSFamily(ctx, osInfo.Family)
	} else {
		// Get all profiles if no OS info available
		profiles, err = m.GetAll(ctx)
	}

	if err != nil {
		return nil, err
	}

	if len(profiles) == 0 {
		return nil, fmt.Errorf("no profiles available")
	}

	// Find the best matching profile
	var bestProfile *db.ScanProfile
	var bestScore int

	for _, profile := range profiles {
		score := m.calculateProfileScore(profile, osInfo)
		// The user named this family on their own profile, so it replaces
		// the built-ins for these hosts.
		if !profile.BuiltIn && targetsFamily(profile, osInfo) {
			score += customFamilyBonus
		}
		if score > bestScore {
			bestScore = score
			bestProfile = profile
		}
	}

	// If no specific match found, return generic default
	if bestProfile == nil {
		return m.GetByID(ctx, "generic-default")
	}

	return bestProfile, nil
}

// targetsFamily reports whether profile names the host's OS family.
func targetsFamily(profile *db.ScanProfile, osInfo *db.OSFingerprint) bool {
	if osInfo == nil || osInfo.Family == "" {
		return false
	}
	return slices.ContainsFunc(profile.OSFamily, func(family string) bool {
		return osfamily.Equal(family, osInfo.Family)
	})
}

// calculateProfileScore calculates how well a profile matches the host OS.
func (m *Manager) calculateProfileScore(profile *db.ScanProfile, osInfo *db.OSFingerprint) int {
	score := 0

	if osInfo == nil {
		// If no OS info, prefer generic profiles
		if len(profile.OSFamily) == 0 {
			score += 10
		}
		return score
	}

	if targetsFamily(profile, osInfo) {
		score += 50
	}

	// Check OS name pattern match
	if osInfo.Name != "" {
		for _, pattern := range profile.OSPattern {
			matched, err := regexp.MatchString(pattern, osInfo.Name)
			if err == nil && matched {
				score += 30
				break
			}
		}
	}

	// Add priority score
	score += profile.Priority

	// Bonus for higher OS detection confidence
	if osInfo.Confidence > 0 {
		score += osInfo.Confidence / confidenceScoringDivisor
	}

	return score
}

// Create creates a new custom scan profile.
func (m *Manager) Create(ctx context.Context, profile *db.ScanProfile) error {
	return m.catalog.Insert(ctx, profile)
}

// Update updates an existing scan profile.
func (m *Manager) Update(ctx context.Context, profile *db.ScanProfile) error {
	return m.catalog.UpdateCustom(ctx, profile)
}

// Delete deletes a custom scan profile.
func (m *Manager) Delete(ctx context.Context, id string) error {
	return m.catalog.DeleteCustom(ctx, id)
}

// GetProfileStats returns statistics about profile usage.
func (m *Manager) GetProfileStats(ctx context.Context) (map[string]int, error) {
	return m.catalog.UsageCounts(ctx)
}

// CloneProfile creates a copy of an existing profile with a new ID.
func (m *Manager) CloneProfile(ctx context.Context, sourceID, newID, newName string) error {
	// Get the source profile
	source, err := m.GetByID(ctx, sourceID)
	if err != nil {
		return fmt.Errorf("failed to get source profile: %w", err)
	}

	// Create the new profile
	newProfile := *source
	newProfile.ID = newID
	newProfile.Name = newName
	newProfile.BuiltIn = false // Custom profiles are never built-in

	return m.Create(ctx, &newProfile)
}
