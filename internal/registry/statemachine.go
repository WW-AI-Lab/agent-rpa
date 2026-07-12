package registry

import (
	"fmt"
	"regexp"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

var evidenceRunRefPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/-]{0,255}$`)

// 版本状态机（任务 4.4，spec：版本状态机与影子回放发布门禁）。
// 合法迁移表之外一律 ErrIllegalTransition（含跳级 draft→published）；
// deprecated 版本保留可查，接口无删除方法（物理删除无路径）。

var legalTransitions = map[skillpkg.Status][]skillpkg.Status{
	skillpkg.StatusDraft:     {skillpkg.StatusTrialing},
	skillpkg.StatusTrialing:  {skillpkg.StatusPublished, skillpkg.StatusDraft},
	skillpkg.StatusPublished: {skillpkg.StatusDeprecated},
}

// checkTransition 校验 from→to 迁移合法性。
// trialing→published 是影子回放发布门禁（设计 D5）：registry 不触发回放，
// 只验证迁移请求携带的凭据——无凭据拒绝、凭据为失败结果拒绝。
func checkTransition(from, to skillpkg.Status, evidence *ShadowReplayEvidence) error {
	allowed := false
	for _, t := range legalTransitions[from] {
		if t == to {
			allowed = true
			break
		}
	}
	if !allowed {
		return fmt.Errorf("%w: %s -> %s", ErrIllegalTransition, from, to)
	}

	if from == skillpkg.StatusTrialing && to == skillpkg.StatusPublished {
		if evidence == nil || !evidenceRunRefPattern.MatchString(evidence.RunRef) {
			return fmt.Errorf("%w: trialing -> published", ErrEvidenceRequired)
		}
		if !evidence.AllAssertions {
			return fmt.Errorf("%w: shadow replay assertions failed", ErrEvidenceFailed)
		}
	}
	return nil
}
