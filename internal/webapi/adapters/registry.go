// Package adapters contains the narrow domain-to-web adapters used by the
// praxisd composition root.  Adapters delegate; they do not own persistence.
package adapters

import (
	"context"
	"errors"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// ErrCapabilityUnavailable is returned by an optional adapter whose upstream
// capability was not assembled. Handlers map it to CAPABILITY_UNAVAILABLE.
var ErrCapabilityUnavailable = errors.New("webapi adapter: capability unavailable")

// RegistryAdapter is a deliberately thin SkillReader adapter. In particular,
// it never scans skill files or queries registry storage directly.
type RegistryAdapter struct {
	registry registry.Registry
}

var _ webapi.SkillReader = (*RegistryAdapter)(nil)

// NewRegistryAdapter returns a stable adapter even when registry is nil. This
// keeps route registration identical before and after the optional gate opens.
func NewRegistryAdapter(r registry.Registry) *RegistryAdapter {
	return &RegistryAdapter{registry: r}
}

func (a *RegistryAdapter) ListSkillsPage(ctx context.Context, filter registry.SkillPageFilter) (registry.SkillPage, error) {
	if a == nil || a.registry == nil {
		return registry.SkillPage{}, ErrCapabilityUnavailable
	}
	lister, ok := a.registry.(interface {
		ListSkillsPage(context.Context, registry.SkillPageFilter) (registry.SkillPage, error)
	})
	if !ok {
		return registry.SkillPage{}, ErrCapabilityUnavailable
	}
	return lister.ListSkillsPage(ctx, filter)
}

func (a *RegistryAdapter) GetSkill(ctx context.Context, skillRef string) (*registry.Skill, error) {
	if a == nil || a.registry == nil {
		return nil, ErrCapabilityUnavailable
	}
	return a.registry.GetSkill(ctx, skillRef)
}

func (a *RegistryAdapter) GetVersion(ctx context.Context, skillRef, version string) (*registry.SkillVersion, error) {
	if a == nil || a.registry == nil {
		return nil, ErrCapabilityUnavailable
	}
	return a.registry.GetVersion(ctx, skillRef, version)
}

func (a *RegistryAdapter) ListVersions(ctx context.Context, skillRef string) ([]*registry.SkillVersion, error) {
	if a == nil || a.registry == nil {
		return nil, ErrCapabilityUnavailable
	}
	return a.registry.ListVersions(ctx, skillRef)
}

func (a *RegistryAdapter) GetDiff(ctx context.Context, skillRef, fromVersion, toVersion string) (*skillpkg.Diff, error) {
	if a == nil || a.registry == nil {
		return nil, ErrCapabilityUnavailable
	}
	return a.registry.GetDiff(ctx, skillRef, fromVersion, toVersion)
}

func (a *RegistryAdapter) GetTrustScore(ctx context.Context, skillRef string) (float64, error) {
	if a == nil || a.registry == nil {
		return 0, ErrCapabilityUnavailable
	}
	return a.registry.GetTrustScore(ctx, skillRef)
}
