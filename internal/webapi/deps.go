package webapi

// Dependencies 是 composition root 注入管理 API 的唯一依赖集合。nil 的可选
// port 必须在 System 中报告 unavailable，对应 handler 返回稳定能力错误。
type Dependencies struct {
	Runs          RunReader
	RunManagement RunManagementReader
	RunOverview   RunManagementOverviewReader
	RunCommands   RunCommander
	Trace         TraceReader
	Metrics       MetricsReader
	Approvals     ApprovalReader
	Skills        SkillReader
	SkillCommands SkillCommander
	Batch         BatchFacade
	Policies      PolicyReaderWriter
	Scheduler     SchedulerFacade
	System        SystemReader
	Redactor      Redactor
	Artifacts     ArtifactReader
	Reports       ValidationReportStore
}
