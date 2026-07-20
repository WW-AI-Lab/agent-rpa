// governance.go 是 orchestration-governance（M4）的 daemon 装配层（tasks 6.2，
// design D12）：把 policy/vault/observability 占位替换为真实实现、给
// orchestrator 注入 Run Manager/Scheduler/Work Queue，并以适配器桥接
// orchestrator 端口与 policy/transport 实现。跨包依赖注入集中在此，
// 治理组件包之间零直接依赖（切片隔离，design「Boundaries and Ownership」）。
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/config"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/observability"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/policy"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/replayrun"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/selfheal"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
	"github.com/WW-AI-Lab/Agent-RPA/internal/service"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
	"github.com/WW-AI-Lab/Agent-RPA/internal/vault"
)

// governance 聚合 M4 治理面装配产物，供 main 注册组件与探索链路消费。
type governance struct {
	Registry                 registry.Registry
	RunModel                 runmodel.Store
	BatchStore               batch.Store
	PolicyStore              policy.Store
	PolicySvc                *policy.Service
	VaultSvc                 *vault.Service
	ObsSvc                   *observability.Service
	RunManager               *orchestrator.RunManager
	Scheduler                *orchestrator.Scheduler
	WorkQueue                *orchestrator.WorkQueue
	ReplayTelemetryAvailable bool
}

// govOption 是治理面装配的可选覆盖项（service-mode tasks 5.2 的注入缝）。
type govOption func(*govOverrides)

type govOverrides struct {
	// serviceStorage 非空时按 service 段选择控制面存储后端（D4：Postgres
	// 在既有 Registry 接口之下替换 SQLite，schema 逐字不变、上层零改动）。
	serviceStorage service.Settings
	// driverReplay 为 true 时用真实 ReplayRunner（replayrun）替换 noDriverReplay
	// 占位（browser-transport-runtime-wiring 2.4）；false（默认）保持占位路径。
	driverReplay bool
}

// withServiceStorage 把 service 段的存储后端选择注入治理面装配。
// 缺省（未配置/backend=sqlite）行为与引入前逐字一致（本地优先，D10）。
func withServiceStorage(settings service.Settings) govOption {
	return func(o *govOverrides) { o.serviceStorage = settings }
}

// withDriverReplay 在 runtime.driver 启用时接入真实回放器；缺省保持
// noDriverReplay 占位（无驱动空池，I-6）。
func withDriverReplay(enabled bool) govOption {
	return func(o *govOverrides) { o.driverReplay = enabled }
}

// assembleGovernance 在同一 SQLite 连接上装配全部治理组件（design D13：
// runmodel/policy/vault/observability 复用 skill-registry 数据库，各自
// 版本化迁移入驻；连接由 registry 组件在 Stop 时统一释放）。
//
// opts 是 service-mode（tasks 5.2）的注入缝：withServiceStorage 按 service
// 段把 skill-registry 存储切到 Postgres 后端（D4：同一 Registry 接口之下、
// schema 逐字不变、上层零改动）。缺省零 opts 行为与引入前逐字一致。
func assembleGovernance(cfg *config.Config, dsn string, transportSvc *transport.Service, logger *slog.Logger, opts ...govOption) (*governance, error) {
	var overrides govOverrides
	for _, opt := range opts {
		opt(&overrides)
	}
	// observability 段语义校验（tasks 8.9）：非法值启动期快速失败。
	obsOpts, err := observability.ParseOptions(cfg.Observability)
	if err != nil {
		return nil, fmt.Errorf("observability 配置校验失败: %w", err)
	}

	db, err := registry.OpenSQLiteDB(dsn)
	if err != nil {
		return nil, err
	}

	// vault：加密静态存储 + Secret Broker + 出口脱敏（I-5）。主密钥经
	// 环境变量惰性注入（PRAXIS_VAULT_KEY，design D9）——启动不要求密钥
	// 在场（守 I-6），首次解引用时缺失才报错。构造先于 registry：service
	// 段的 Postgres DSN 可能以 %vault:...% 占位承载凭据，后端选择需要
	// Secret Broker 在场（service-mode tasks 5.2）。
	vaultStore, err := vault.NewStoreOn(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	redactor := vault.NewRedactor()
	broker := vault.NewBroker(vault.NewVault(vaultStore, nil), redactor)
	vaultSvc := vault.New(vault.WithBroker(broker))

	regStore, err := newGovernanceRegistry(overrides.serviceStorage, db, broker)
	if err != nil {
		db.Close()
		return nil, err
	}
	runStore, err := runmodel.NewStoreOn(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	batchStore, err := batch.NewStoreOn(db)
	if err != nil {
		db.Close()
		return nil, err
	}

	// policy：Site Policy 存储 + 准入门。会话层活跃数视图（ConcurrencyView）
	// 待 session-pool 暴露按域计数后接入；缺省 nil = 准入侧并发判定以
	// 策略上限对 0 活跃数，会话层护栏仍由 session-pool 独立强制执行。
	policyStore, err := policy.NewStoreOn(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	policySvc := policy.New(policy.WithStore(policyStore))

	// observability：Run Store 留痕（出口过 vault 脱敏闸）+ 告警监测 +
	// trust_score（只经 registry.SetTrustScore 写路径，design D7）+
	// artifact 治理（沿用 multimodal-sensing 冻结的文件布局，design D11）。
	obsRunStore, err := observability.NewRunStoreOn(db, redactor.Redact)
	if err != nil {
		db.Close()
		return nil, err
	}
	monitor := observability.NewMonitor(runStore, obsOpts)
	trust := observability.NewTrustUpdater(runStore, regStore, obsRunStore, obsOpts)
	gc := observability.NewArtifactGC(defaultArtifactsDir(),
		observability.NewRunModelStateView(runStore), obsOpts)
	obsSvc := observability.New(
		observability.WithRunStore(obsRunStore),
		observability.WithMonitor(monitor),
		observability.WithTrustUpdater(trust),
		observability.WithArtifactGC(gc),
	)

	// orchestrator：Run Manager 经端口消费 policy 准入与 session-pool 会话；
	// 回放端口在真实驱动装配前为占位（对齐探索链路 NoTransportDialer 先例），
	// 持久化降级告警走 daemon 日志。
	alert := func(msg string, err error) {
		logger.Warn(msg, "component", "orchestrator", "error", err)
	}
	// 回放器装配（browser-transport-runtime-wiring 2.4）：启用驱动时用真实
	// replayrun.Runner（按 SkillRef@Version 载入技能包 + 经租约借浏览器句柄 +
	// interpreter 0 Token 回放 + vault 解引用 + ReplayTelemetry 留痕）；禁用时
	// 保持 noDriverReplay 占位。真实 runner 实现 ReplayTelemetry，故
	// observedReplayRunner 自动可用（replay telemetry 由 unavailable 转可用）。
	baseRunner := orchestrator.ReplayRunner(noDriverReplay{})
	if overrides.driverReplay {
		baseRunner = replayrun.New(regStore,
			replayrun.WithVaultResolver(broker),
			replayrun.WithSelfHeal(newReplaySelfHealFactory(regStore)),
		)
	}
	observedRunner := newObservedReplayRunner(baseRunner, obsRunStore, alert)
	rm := orchestrator.NewRunManager(runStore,
		&policyGate{engine: policySvc.Engine()},
		&transportBroker{svc: transportSvc},
		observedRunner,
		orchestrator.WithRunAlert(alert),
	)
	attachTerminalObservability(rm, runStore, obsSvc, logger, redactor)
	sched := orchestrator.NewScheduler(rm)
	wq := orchestrator.NewWorkQueue(rm, orchestrator.QueueConfig{})

	return &governance{
		Registry:                 regStore,
		RunModel:                 runStore,
		BatchStore:               batchStore,
		PolicyStore:              policyStore,
		PolicySvc:                policySvc,
		VaultSvc:                 vaultSvc,
		ObsSvc:                   obsSvc,
		RunManager:               rm,
		Scheduler:                sched,
		WorkQueue:                wq,
		ReplayTelemetryAvailable: observedRunner.available,
	}, nil
}

// newReplaySelfHealFactory 为每次真实回放构造 Run 级 self-heal hook。L1 所需的
// 重采、确定性融合、候选验证、locator 计划与契约重试全部接真实实现；L2/L3
// 认知路由仍遵守 I-6：本装配点没有可用 attached Router 时，Coordinator 按既有
// 降级语义升级人工，而不是把 Agent/LLM 塞进确定性回放器。这样 replayrun 只持
// HookFactory 接缝，具体自愈依赖仍由 composition root 组装。
func newReplaySelfHealFactory(store registry.Registry) replayrun.HookFactory {
	return func(runID, skillRef, version string, client browsernode.BrowserNodeClient, session *browsernode.SessionHandle, page *browsernode.PageRef) interpreter.SelfHealHook {
		orch := sensing.NewOrchestrator(client)
		coordinator := selfheal.New(runID, selfheal.Deps{
			Fuser:     sensing.NewDeterministicFuser(),
			Snapshots: selfheal.NewSensingSnapshots(orch, session, page),
			Verifier:  selfheal.NewBrowserVerifier(client, session, page),
			Mapper:    selfheal.NewLocatorMapper(),
			Plans:     selfheal.NewLocatorPlans(store),
			Retrier:   selfheal.NewContractRetrier(client, nil, session, page),
			Registry:  store,
		})
		return selfheal.NewHook(coordinator, skillRef, version)
	}
}

// newGovernanceRegistry 按 service 段选择 skill-registry 存储后端
// （service-mode D4）：缺省/sqlite 走共库 SQLite（与引入前逐字一致）；
// postgres 经既有 Registry 接口之下的 pg 实现切换，schema 逐字不变、
// 上层调用方零改动。DSN 支持 %vault:...% 占位（I-5：含凭据的连接串
// 只经占位，运行时解引用仅驻进程内存）。
func newGovernanceRegistry(settings service.Settings, db *sql.DB, broker *vault.Broker) (registry.Registry, error) {
	if settings.Storage.Backend != service.StoragePostgres {
		return registry.NewSQLiteOn(db)
	}
	dsn := settings.Storage.DSN
	if service.IsVaultRef(dsn) {
		resolved, err := broker.Resolve(context.Background(), dsn)
		if err != nil {
			return nil, fmt.Errorf("解引用 service.storage.dsn %s 失败: %w", settings.Storage.DSN, err)
		}
		dsn = resolved
	}
	pg, err := registry.OpenPostgres(dsn)
	if err != nil {
		return nil, fmt.Errorf("Postgres 存储后端装配失败: %w", err)
	}
	// 共库连接的统一释放归 registry 组件（design D13）：registry 存储被
	// 替换为 Postgres 后，仍由该组件的 Close 连带关闭共库 SQLite 连接，
	// 否则 runmodel/policy/vault/observability 的共享连接无人收尾。
	return &registryClosingSharedDB{Registry: pg, shared: db}, nil
}

type registryClosingSharedDB struct {
	registry.Registry
	shared *sql.DB
}

func (r *registryClosingSharedDB) Close() error {
	err := r.Registry.Close()
	if cerr := r.shared.Close(); err == nil {
		err = cerr
	}
	return err
}

// replayTelemetrySource 是真实执行 adapter 的可选留痕出口。接口放在
// composition root，避免 orchestrator 依赖 interpreter/observability；真实
// adapter 按结构实现即可被自动接线，未实现时 System 明确 unavailable。
type replayTelemetrySource interface {
	ReplayTelemetry(runID string) ([]interpreter.NodeRecord, []observability.NetworkEvent)
}

type observedReplayRunner struct {
	inner     orchestrator.ReplayRunner
	source    replayTelemetrySource
	store     *observability.RunStore
	alert     runmodel.AlertFunc
	available bool
}

func newObservedReplayRunner(inner orchestrator.ReplayRunner, store *observability.RunStore, alert runmodel.AlertFunc) *observedReplayRunner {
	source, ok := inner.(replayTelemetrySource)
	return &observedReplayRunner{inner: inner, source: source, store: store, alert: alert, available: ok && store != nil}
}

func (r *observedReplayRunner) Replay(ctx context.Context, req orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error) {
	result, replayErr := r.inner.Replay(ctx, req)
	if !r.available {
		return result, replayErr
	}
	records, network := r.source.ReplayTelemetry(req.RunID)
	steps := make([]observability.StepTrace, len(records))
	for i := range records {
		steps[i] = observability.StepFromNodeRecord(records[i])
	}
	if err := r.store.SaveTrace(ctx, req.RunID, steps); err != nil {
		r.alert("webapi: Trace 留痕写入失败（已降级）", err)
	}
	for _, event := range network {
		if err := r.store.RecordNetwork(ctx, req.RunID, event); err != nil {
			r.alert("webapi: 网络摘要写入失败（已降级）", err)
		}
	}
	return result, replayErr
}

func attachTerminalObservability(rm *orchestrator.RunManager, runs runmodel.Store, obs *observability.Service, logger *slog.Logger, redactor *vault.Redactor) {
	if rm == nil || runs == nil || obs == nil || obs.RunStore() == nil {
		return
	}
	rm.AddRunFinishedListener(func(ctx context.Context, run *runmodel.Run, _ map[string]any) {
		metric := observability.MetricFromRun(run)
		heals, err := runs.ListHealEvents(ctx, run.RunID)
		if err != nil {
			logger.Warn("query heal events for terminal observability failed", "component", "observability", "run_id", run.RunID, "error", redactor.Redact(err.Error()))
		} else {
			metric.HealEvents = len(heals)
		}
		if err := obs.RunStore().RecordRun(ctx, metric); err != nil {
			logger.Warn("record terminal run metric failed", "component", "observability", "run_id", run.RunID, "error", redactor.Redact(err.Error()))
		}
		if alert := observability.GateCheck(run, heals); alert != nil {
			logger.Warn(redactor.Redact(alert.Message), "component", "observability", "kind", alert.Kind, "run_id", run.RunID)
		}
		if run.SkillRef != "" && obs.TrustUpdater() != nil {
			if _, alert, err := obs.TrustUpdater().UpdateTrustScore(ctx, run.SkillRef); err != nil {
				logger.Warn("update trust score failed", "component", "observability", "skill_ref", run.SkillRef, "error", redactor.Redact(err.Error()))
			} else if alert != nil {
				logger.Warn(redactor.Redact(alert.Message), "component", "observability", "kind", alert.Kind, "skill_ref", run.SkillRef)
			}
		}
	})
}

// defaultArtifactsDir 是 artifact 治理根目录：与 multimodal-sensing 的
// 本地文件布局约定一致（baseDir/run_<id>/step<N>.png）。目录路径的配置化
// 随存储配置 change 落地，当前取用户目录下的固定位置。
func defaultArtifactsDir() string {
	return filepath.Join(defaultDataRoot(), "artifacts")
}

// defaultDataRoot 是生产治理数据的统一根。PRAXIS_DATA_DIR 只承载进程级
// 覆盖，不进入 HTTP 响应；默认 ~/.praxis。目录由 prepareGovernanceDSN 以
// 保守权限创建，测试仍可显式向 assembleGovernance 传 :memory:。
func defaultDataRoot() string {
	if override := os.Getenv("PRAXIS_DATA_DIR"); override != "" {
		return filepath.Clean(override)
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".praxis")
	}
	return filepath.Join(os.TempDir(), "praxis")
}

func prepareGovernanceDSN() (string, error) {
	root := defaultDataRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("创建治理数据目录失败: %w", err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return "", fmt.Errorf("收紧治理数据目录权限失败: %w", err)
	}
	return filepath.Join(root, "praxis.db"), nil
}

// policyGate 把 policy.Engine 适配为 orchestrator.AdmissionGate。
type policyGate struct{ engine *policy.Engine }

var _ orchestrator.AdmissionGate = (*policyGate)(nil)

func (g *policyGate) Admit(ctx context.Context, req orchestrator.AdmissionRequest) (orchestrator.AdmissionDecision, error) {
	d := g.engine.Admit(ctx, policy.AdmissionRequest{
		RunID:          req.RunID,
		Mode:           req.Mode,
		Domain:         req.Domain,
		HighRiskAction: req.HighRisk,
		Trigger:        policy.TriggerKind(req.Origin),
	})
	if d.NeedsApproval {
		// 未授权高风险动作准入放行、在执行层导向审批点（policy spec：导向
		// 审批而非拒绝或静默执行）：动作级拦截由回放适配层在命中高风险步时
		// 以 EscalationSignal 暂停 Run，经 orchestrator 审批回环处置。
		return orchestrator.AdmissionDecision{Admitted: true, Reason: d.Reason}, nil
	}
	reason := d.Reason
	if d.Detail != "" {
		reason = d.Reason + ": " + d.Detail
	}
	return orchestrator.AdmissionDecision{Admitted: d.Admitted, Reason: reason}, nil
}

// transportBroker 把 transport 组件适配为 orchestrator.SessionBroker：
// 会话申请携带身份与档位（暖复用/护栏计数准确，I-3），释放经 transport
// 单点回到 session-pool（配额回收不旁路）。无驱动空池时 Acquire 返回
// 结构化错误，Run 安全失败（I-6 合法形态）。
type transportBroker struct{ svc *transport.Service }

var _ orchestrator.SessionBroker = (*transportBroker)(nil)

func (b *transportBroker) Acquire(ctx context.Context, req orchestrator.AcquireRequest) (orchestrator.SessionLease, error) {
	esc, err := b.svc.AcquireForRequest(ctx, core.IdentityRequest{
		Domain:   req.Domain,
		Identity: req.Identity.Seed,
		Profile:  req.Identity.Profile,
	}, tierFromString(req.Tier))
	if err != nil {
		return nil, err
	}
	return &transportLease{svc: b.svc, esc: esc}, nil
}

type transportLease struct {
	svc *transport.Service
	esc interface {
		Session() core.Session
	}
}

func (l *transportLease) ID() string {
	if sess := l.esc.Session(); sess != nil {
		return sess.ID()
	}
	return ""
}

func (l *transportLease) Release(ctx context.Context) error {
	if sess := l.esc.Session(); sess != nil {
		return l.svc.ReleaseSession(ctx, sess)
	}
	return nil
}

// BrowserSession 向回放消费方暴露租约底层的浏览器会话句柄（D1，session-pool
// spec）：从会话池正常 Acquire 得到的 core.Session 取其 BrowserNode 适配器，
// 经 RawClient 借出原始 14 方法 gRPC 客户端 + 会话句柄交解释器执行 0 Token
// 回放。只读借用：会话仍经 Release 归还池，护栏计数不旁路（守 I-3）。
// 空池/无驱动或适配器未暴露原始客户端时返回 (nil, nil, nil)，回放安全失败（I-6）。
func (l *transportLease) BrowserSession() (browsernode.BrowserNodeClient, *browsernode.SessionHandle, *browsernode.PageRef) {
	sess := l.esc.Session()
	if sess == nil {
		return nil, nil, nil
	}
	node := sess.Node()
	if node == nil {
		return nil, nil, nil
	}
	// 具体驱动的原始客户端只经适配器暴露的 RawClient 借出（I-1：装配层用结构
	// 接口取用，不 import 具体驱动包）；in-memory fake（Node 返回非适配器）
	// 无此方法即视为无浏览器句柄。
	raw, ok := node.(interface {
		RawClient() browsernode.BrowserNodeClient
	})
	if !ok {
		return nil, nil, nil
	}
	client := raw.RawClient()
	if client == nil {
		return nil, nil, nil
	}
	h := sess.Handle()
	p := sess.Page()
	var page *browsernode.PageRef
	if p.ID != "" {
		page = &browsernode.PageRef{Id: p.ID}
	}
	return client, &browsernode.SessionHandle{Id: h.ID}, page
}

// tierFromString 把 Run 记录的档位字符串映射为领域档位；未知/空值取
// Unspecified（session-pool 视为任意兼容档位）。
func tierFromString(tier string) core.Tier {
	switch tier {
	case "T0":
		return core.TierT0
	case "T1":
		return core.TierT1
	case "T2":
		return core.TierT2
	case "T3":
		return core.TierT3
	default:
		return core.TierUnspecified
	}
}

// noDriverReplay 是 ReplayRunner 的无驱动占位（对齐探索链路 NoTransportDialer
// 先例）：真实回放适配（技能包加载 + BrowserNode 客户端 + interpreter.Run）
// 随传输驱动装配落地，本占位保证编排路径结构完整且失败诚实（I-6）。
type noDriverReplay struct{}

var _ orchestrator.ReplayRunner = noDriverReplay{}

func (noDriverReplay) Replay(ctx context.Context, req orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error) {
	return nil, fmt.Errorf("praxisd: 未装配传输驱动，回放暂不可用（run %s）", req.RunID)
}
