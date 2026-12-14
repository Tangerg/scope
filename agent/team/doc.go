// Package team composes decision-driven collaboration from exact Programs. A
// coordinator consumes [Turn] and returns [Decision]; workers use ordinary inputs
// and outputs. Model-backed coordinators compose interaction with workflow
// transforms that render Turn and decode Decision.
//
// ModeContinue starts another coordinator turn while workers run; ModeWait first
// observes at least one task outcome, including one that arrived during the
// current turn. Start failures, task failures, and control rejections stay
// explicit facts, and a coordinator failure or exhausted turn bound ends the
// collaboration. A Decision transfers its working state and work declarations
// into the execution, and the team keeps task history for later turns.
//
// Controls compile to child-signal or child-cancel Effects: a cancellation
// receipt records intent, and the task's Exit records release. A task key names
// one finite execution; follow-up work uses a new key whose input carries the
// prior results. Completion cancels and drains the remaining tasks before the
// team exits.
package team
