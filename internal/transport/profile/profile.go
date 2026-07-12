package profile

import (
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// defaultSeed 是既未显式指定身份、又无轮换候选时的稳定兜底逻辑身份。
// 取固定值而非随机，保证"未指定身份"的请求跨会话仍复用同一持久化状态（连续性）。
const defaultSeed = "default"

// tempStateSubdir 是 StateBaseDir 缺省时在系统临时目录下派生的命名空间子目录，
// 避免与其它程序的临时文件混淆；同进程内 os.TempDir() 稳定，故同身份跨 Select 稳定。
const tempStateSubdir = "praxis-profile-state"

// Store 是 Identity Profile 库的实现，满足 core.ProfileStore。
// 不可变字段（catalog/stateBase/goos/goarch/轮换配置）在 New 后只读，可无锁并发读取；
// 唯一可变状态是按域轮换游标 rotation，由 mu 串行化，保证 -race 下选取正确。
type Store struct {
	mu       sync.Mutex
	rotation map[string]rotationState // key=域，value=该域当前轮换游标

	catalog   []profileDef
	stateBase string
	goos      string
	goarch    string

	rotationThreshold int
	candidateSeeds    []string

	logger *slog.Logger
}

// rotationState 是单个域的轮换游标：当前候选下标 + 当前身份已被选次数。
type rotationState struct {
	index int
	count int
}

// Option 用于在构造时覆盖默认行为，主要服务于可测性（如注入宿主 GOOS/GOARCH）。
type Option func(*Store)

// WithHostOS 覆盖宿主 GOOS/GOARCH，用于在任意机器上测试「宿主 OS 匹配」逻辑，
// 使 darwin/arm64 的 Mac 画像选取无需真的在 Mac 上运行。
func WithHostOS(goos, goarch string) Option {
	return func(s *Store) {
		s.goos = goos
		s.goarch = goarch
	}
}

var _ core.ProfileStore = (*Store)(nil)

// New 创建 Identity Profile 库。logger 可为 nil（回退 slog.Default）。
// StateBaseDir 为空时在系统临时目录下派生一个稳定基址（缺省不报错、可离线运行）。
func New(cfg core.RuntimeConfig, logger *slog.Logger, opts ...Option) *Store {
	if logger == nil {
		logger = slog.Default()
	}
	base := cfg.Profile.StateBaseDir
	if base == "" {
		base = filepath.Join(os.TempDir(), tempStateSubdir)
	}
	s := &Store{
		rotation:          map[string]rotationState{},
		catalog:           builtinCatalog,
		stateBase:         base,
		goos:              runtime.GOOS,
		goarch:            runtime.GOARCH,
		rotationThreshold: cfg.Profile.RotationThreshold,
		candidateSeeds:    cfg.Profile.CandidateSeeds,
		logger:            logger.With("component", "profile"),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Select 为一次会话请求解析出稳定身份：先定逻辑身份（seed），再定画像（profile）与地理，
// 最后派生该身份专属的持久化状态目录。契约见 core.ProfileStore.Select。
func (s *Store) Select(req core.IdentityRequest) (core.Identity, error) {
	seed := s.resolveSeed(req)
	name, geo := s.resolveProfile(req)

	spec := core.IdentitySpec{Profile: name, Seed: seed}
	id := core.Identity{
		Spec:     spec,
		Geo:      geo,
		StateDir: s.stateDirFor(spec),
	}

	// 观测日志刻意只带结构上非机密的字段（域/画像/状态目录）：seed 可能被上层用作
	// 任意标签，绝不进日志；StateDir 由 hash 派生、不含 seed 明文，故日志天然无机密（I-5）。
	s.logger.Debug("identity selected",
		"domain", req.Domain, "profile", name, "state_dir", id.StateDir)
	return id, nil
}

// resolveSeed 决定逻辑身份：显式指定优先（且不参与轮换）；否则在启用轮换时按域轮换，
// 未启用轮换则取首个候选，最终兜底 defaultSeed。显式身份不轮换，保证"指定身份"可长期累积声誉。
func (s *Store) resolveSeed(req core.IdentityRequest) string {
	if req.Identity != "" {
		return req.Identity
	}
	if s.rotationThreshold > 0 && len(s.candidateSeeds) > 0 {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.rotateSeedLocked(req.Domain)
	}
	if len(s.candidateSeeds) > 0 {
		return s.candidateSeeds[0]
	}
	return defaultSeed
}

// rotateSeedLocked 返回当前候选身份并推进游标：单身份被选次数达阈值后切到下一候选，
// 防止单身份声誉累积。按域独立游标，避免不相关域共享计数导致过早/过晚轮换。
// 调用方须持有 s.mu。
func (s *Store) rotateSeedLocked(domain string) string {
	st := s.rotation[domain]
	if st.index >= len(s.candidateSeeds) {
		st.index = 0
	}
	seed := s.candidateSeeds[st.index]
	st.count++
	if st.count >= s.rotationThreshold {
		st.index = (st.index + 1) % len(s.candidateSeeds)
		st.count = 0
	}
	s.rotation[domain] = st
	return seed
}

// resolveProfile 决定画像与其地理，三条规则按优先级：
//  1. 显式 req.Profile —— 直接采用（命中目录则带其地理，未命中则地理留空由自检门处理）；
//  2. 带 ProxyGeo —— 选地理一致的画像（守 I-3）；无地理一致画像时退回宿主默认，
//     此时其地理与出口冲突，交生命周期自检门以 GeoMismatch 拒启；
//  3. 都未指定 —— 宿主 OS 匹配（本地形状最一致）。
func (s *Store) resolveProfile(req core.IdentityRequest) (string, core.Geo) {
	if req.Profile != "" {
		if def, ok := s.lookup(req.Profile); ok {
			return def.name, def.geo
		}
		return req.Profile, core.Geo{}
	}
	if req.ProxyGeo != nil {
		if def, ok := s.pickGeoConsistent(*req.ProxyGeo); ok {
			return def.name, def.geo
		}
		def := s.hostDefaultProfile()
		return def.name, def.geo
	}
	def := s.hostDefaultProfile()
	return def.name, def.geo
}

// lookup 按画像名在目录中查找登记项。
func (s *Store) lookup(name string) (profileDef, bool) {
	for _, def := range s.catalog {
		if def.name == name {
			return def, true
		}
	}
	return profileDef{}, false
}
