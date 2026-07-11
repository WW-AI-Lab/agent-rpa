package skillpkg

// Validate 是技能包校验的唯一公共入口（供 crystallizer/registry/interpreter 进程内调用）。
// 一次运行聚合结构 + 语义 + 不变量全部错误，不首错即停（spec：校验器错误报告）。
//
// 分层职责（design.md：两层职责清晰）：
//  1. structural  —— JSON Schema（封闭 schema，D2 主防线）
//  2. semantic    —— 图连通性 / 定位器与断言约束 / 变量绑定可解析
//  3. invariant-i2 —— 时序/轨迹字段黑名单（任意层级，兜开放结构）
//  4. invariant-i5 —— %vault:...% 白名单 + 明文机密启发式
//
// 结构校验失败不阻断其余层：语义层在可解析的部分上尽力而为，
// 以便结晶器一次拿到尽可能完整的修复清单。
func Validate(doc []byte) (*SkillPackage, *Report) {
	report := &Report{}

	validateStructural(doc, report)

	pkg, err := Parse(doc)
	if err != nil {
		// 连 JSON 都不是或类型完全对不上：结构层已报错，语义层无从进行。
		if report.Valid() {
			report.Add("", CategoryStructural, err.Error())
		}
		return nil, report
	}

	validateGraph(pkg, report)
	validateBindings(pkg, report)
	checkInvariantI2(doc, pkg, report)
	checkInvariantI5(doc, pkg, report)

	pkg.Normalize()
	return pkg, report
}
