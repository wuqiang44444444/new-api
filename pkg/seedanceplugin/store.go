package seedanceplugin

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
)

var (
	ErrUnavailable = errors.New("the seedance-link extension plugin is unavailable for the requested protocol")

	// ErrVersionUnavailable is returned when the exact plugin
	// version frozen on a task cannot be resolved from the version store.
	// Callers treat it as fail-closed (reconciliation), never as a refund or
	// a fallback to the active version.
	ErrVersionUnavailable = errors.New("the frozen seedance-link plugin version is unavailable")
)

type CompiledVersion struct {
	version    string
	sourceHash string
	Plugin     *pluginruntime.LoadedPlugin
	Info       pluginruntime.SeedanceExtensionInfo
}

type Store struct {
	mu         sync.RWMutex
	compiled   map[string]*CompiledVersion
	active     *CompiledVersion
	activeID   int64
	seeded     map[string]bool
	syncErrors []string
}

// Default is the single compiled-version store shared by video and asset operations.
var Default = NewStore()

func NewStore() *Store {
	return &Store{compiled: make(map[string]*CompiledVersion), seeded: make(map[string]bool)}
}

func sourceHashOf(source string) string {
	return fmt.Sprintf("%x", common.Sha256Raw([]byte(source)))
}

// EnsureSeeded inserts the embedded extension artifact into the version
// store when absent, then automatically promotes a newer bundled version.
// Publication validates existing Channels and preserves immutable history.
// Completion is recorded only after promotion succeeds, so failures retry.
func (s *Store) EnsureSeeded(ctx context.Context) error {
	// The embedded artifact cannot change during this process. Check completed
	// seeding before compiling; only successful persistence sets this marker.
	s.mu.RLock()
	seeded := len(s.seeded) != 0
	s.mu.RUnlock()
	if seeded {
		return nil
	}
	source := plugins.SeedanceSource()
	plugin, _, err := pluginruntime.CompileSeedanceExtension(source, pluginruntime.Options{}, pluginruntime.SeedanceHostContract())
	if err != nil {
		return fmt.Errorf("embedded seedance-link artifact is invalid: %w", err)
	}
	version := plugin.Meta.Version

	existing, err := model.GetTaskPluginVersion(pluginruntime.SeedancePluginKey, version)
	if err == nil && existing != nil {
		if string(existing.Source) != source || existing.APIVersion != plugin.Meta.APIVersion {
			return errors.New("embedded Seedance version conflicts with its stored artifact; publish a new version")
		}
		if err := model.PromoteEmbeddedSeedancePlugin(version, sourceHashOf(source)); err != nil {
			return err
		}
		s.markSeeded(version)
		return nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	seed := model.TaskPlugin{
		Key:        pluginruntime.SeedancePluginKey,
		APIVersion: plugin.Meta.APIVersion,
		Version:    version,
		Source:     model.LongText(source),
		SourceHash: sourceHashOf(source),
		Enabled:    true,
		Remark:     "embedded Seedance Link extension artifact",
	}
	if err = model.SaveTaskPlugin(&seed); err != nil {
		return fmt.Errorf("seed embedded seedance-link artifact %s: %w", version, err)
	}
	if err = model.PromoteEmbeddedSeedancePlugin(version, seed.SourceHash); err != nil {
		return err
	}
	s.markSeeded(version)
	return nil
}

// markSeeded records a completed seed. Once set, the process does not seed
// the same version again, so deleting a dependency-free version is not
// undone by the sync loop itself.
func (s *Store) markSeeded(version string) {
	s.mu.Lock()
	s.seeded[version] = true
	s.mu.Unlock()
}

// SyncSnapshot publishes only validated active artifacts. Failed compilation
// is visible and stops new admission; it never silently substitutes cached code.
// Objects already pinned by running requests are not modified.
func (s *Store) SyncSnapshot(ctx context.Context, rows []model.TaskPlugin) error {
	var active *CompiledVersion
	var activeID int64
	var syncErrors []string
	for i := range rows {
		row := rows[i]
		if row.Key != pluginruntime.SeedancePluginKey || !row.Active || !row.Enabled {
			continue
		}
		entry, entryErr := s.compileRow(&row, true)
		if entryErr != nil {
			syncErrors = append(syncErrors, fmt.Sprintf("seedance-link %s: %v", row.Version, entryErr))
			continue
		}
		active, activeID = entry, row.Id
	}
	s.mu.Lock()
	activeChanged := s.active != active
	s.active, s.activeID = active, activeID
	if len(syncErrors) > 0 {
		s.syncErrors = syncErrors
	} else {
		s.syncErrors = nil
	}
	s.mu.Unlock()
	if activeChanged {
		model.InvalidatePricingCache()
	}
	return nil
}

func (s *Store) compileRow(row *model.TaskPlugin, publishing bool) (*CompiledVersion, error) {
	s.mu.RLock()
	entry := s.compiled[row.Version]
	s.mu.RUnlock()
	if entry != nil && row.SourceHash != "" && entry.sourceHash == row.SourceHash {
		return entry, nil
	}
	source, err := row.LinkPluginSource(publishing)
	if err != nil {
		return nil, err
	}
	digest := row.SourceHash
	if digest == "" {
		// Legacy rows require reading the source on each lookup, but an unchanged
		// artifact still shares its compiled engine.
		digest = sourceHashOf(source)
		if entry != nil && entry.sourceHash == digest {
			return entry, nil
		}
	}
	plugin, info, err := pluginruntime.CompileSeedanceExtension(source, pluginruntime.Options{}, pluginruntime.SeedanceHostContract())
	if err != nil {
		return nil, err
	}
	if plugin.Meta.Version != row.Version {
		return nil, fmt.Errorf("artifact meta version %s does not match stored version %s", plugin.Meta.Version, row.Version)
	}
	next := &CompiledVersion{version: row.Version, sourceHash: digest, Plugin: plugin, Info: info}
	s.mu.Lock()
	defer s.mu.Unlock()
	if current := s.compiled[row.Version]; current != nil && current.sourceHash == digest {
		return current, nil
	}
	s.compiled[row.Version] = next
	return next, nil
}

// ActiveFor returns the active compiled extension when it declares the
// migrated protocol. New requests fail closed otherwise.
func (s *Store) ActiveFor(protocol dto.VideoUpstreamProtocol) (*pluginruntime.LoadedPlugin, error) {
	entry, err := s.ActiveEntryFor(protocol)
	if err != nil {
		return nil, err
	}
	return entry.Plugin, nil
}

// ActiveEntryFor resolves code and its declaration under the same snapshot
// lock. A request must never read the active declaration again after this pin.
func (s *Store) ActiveEntryFor(protocol dto.VideoUpstreamProtocol) (*CompiledVersion, error) {
	s.mu.RLock()
	active, id := s.active, s.activeID
	s.mu.RUnlock()
	if active == nil || !seedanceInfoDeclaresProtocol(active.Info, string(protocol)) {
		return nil, ErrUnavailable
	}
	// Only persisted publications have a row id. Do not hold the store lock
	// during a database call or re-check an already pinned request.
	if id != 0 && !model.SeedancePluginAdmits(id, active.version) {
		return nil, ErrUnavailable
	}
	return active, nil
}

// ManagementEntry lets an administrator repair a configuration when
// activation was blocked before the runtime snapshot could be installed.
// Always validate the published row. Never change request admission here.
func (s *Store) ManagementEntry(protocol dto.VideoUpstreamProtocol) (*CompiledVersion, error) {
	row, err := model.GetTaskPluginVersion(pluginruntime.SeedancePluginKey, "")
	if err != nil || !row.Active || !row.Enabled {
		return nil, ErrUnavailable
	}
	entry, err := s.compileRow(row, true)
	if err != nil || !seedanceInfoDeclaresProtocol(entry.Info, string(protocol)) {
		return nil, ErrUnavailable
	}
	return entry, nil
}

// ResolveVersion compiles (or reuses) the exact plugin version frozen on a
// task. The database row is always read first so deleted versions stop
// resolving; disabled-but-present versions keep resolving, which separates
// "stop accepting new requests" from "stop executing history".
func (s *Store) ResolveVersion(ctx context.Context, version string) (*pluginruntime.LoadedPlugin, error) {
	if version == "" {
		return nil, ErrVersionUnavailable
	}
	row, err := model.GetLinkPluginMetadata(pluginruntime.SeedancePluginKey, version)
	if errors.Is(err, model.ErrLinkPluginReadUnavailable) {
		return nil, err
	}
	if err != nil {
		return nil, ErrVersionUnavailable
	}
	entry, entryErr := s.compileRow(row, false)
	if errors.Is(entryErr, model.ErrLinkPluginReadUnavailable) {
		return nil, entryErr
	}
	if entryErr != nil {
		return nil, ErrVersionUnavailable
	}
	return entry.Plugin, nil
}

// Describe returns control-plane diagnostics.
func (s *Store) Describe() (activeVersion string, errors []string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.active != nil {
		activeVersion = s.active.version
	}
	if len(s.syncErrors) > 0 {
		errors = append([]string(nil), s.syncErrors...)
	}
	return activeVersion, errors
}

// seedanceInfoDeclaresProtocol reports whether the compiled artifact
// implements the named Seedance protocol.
func seedanceInfoDeclaresProtocol(info pluginruntime.SeedanceExtensionInfo, protocol string) bool {
	for _, name := range info.Protocols {
		if name == protocol {
			return true
		}
	}
	return false
}
