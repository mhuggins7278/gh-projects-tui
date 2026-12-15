package ui

import "fmt"

type boardWriteEffect uint8

const (
	boardWriteReadback boardWriteEffect = iota
	boardWriteComplete
	boardWriteRefreshDetail
)

// acceptWriteResult updates the confirmed baseline and describes the next
// effect. The caller owns the write identity check and command dispatch.
func (session *boardMutationSession) acceptWriteResult(result mutationAttemptResult) boardWriteEffect {
	plan := *session.plan
	if session.optimisticBoardMove(plan.intent) && !result.ambiguous {
		switch {
		case result.err == nil:
			applyBoardMutationPlan(&session.canonicalItems, plan)
			session.lastSuccess = plan.intent.description + " saved"
		case result.fieldSaved:
			// Keep the acknowledged field and revert the failed position write.
			plan.hasPosition = false
			applyBoardMutationPlan(&session.canonicalItems, plan)
			if session.notice == "" {
				session.notice = fmt.Sprintf("%s partially saved: %v; the position change was reverted", plan.intent.description, result.err)
			}
		default:
			if session.notice == "" {
				session.notice = fmt.Sprintf("%s failed: %v; the move was reverted", plan.intent.description, result.err)
			}
		}
		return boardWriteComplete
	}

	// A definitive terminal write needs no readback. If dependents remain,
	// keep the existing canonical-read policy for field and table writes.
	if result.err == nil && len(session.intents) == 1 {
		session.lastSuccess = plan.intent.description + " saved"
		session.canonicalItems = cloneItems(plan.beforeItems)
		applyBoardMutationPlan(&session.canonicalItems, plan)
		return boardWriteRefreshDetail
	}

	session.attempt = &result
	return boardWriteReadback
}
