package app

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/images"
	"github.com/Lewin671/remote-agent/clientcore/domain/lists"
	"github.com/Lewin671/remote-agent/clientcore/screens"
	"github.com/Lewin671/remote-agent/clientcore/security"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

func isAccountCacheWriteEffect(eff *corev1.Effect) bool {
	if eff == nil {
		return false
	}
	if st := eff.GetStorage(); st != nil {
		switch st.GetEffect().(type) {
		case *corev1.StorageEffect_CacheWrite,
			*corev1.StorageEffect_SaveHomeScope,
			*corev1.StorageEffect_PersistClientPrefs,
			*corev1.StorageEffect_UsageCacheWrite,
			*corev1.StorageEffect_ScheduleWriteCache,
			*corev1.StorageEffect_ScheduleSaveSeen:
			return true
		case *corev1.StorageEffect_ConnectionQualityStore:
			if cq := st.GetConnectionQualityStore(); cq != nil && cq.Op != connQualityOpDelete {
				return true
			}
		}
	}
	if md := eff.GetMedia(); md != nil {
		switch md.GetEffect().(type) {
		case *corev1.MediaEffect_SharedFileWriteChunk,
			*corev1.MediaEffect_SharedFileVerifyAndCommit,
			*corev1.MediaEffect_DraftStorageWrite:
			return true
		}
	}
	return false
}

func filterAccountCacheWritesForExit(effects []*corev1.Effect) []*corev1.Effect {
	dst := effects[:0]
	for _, eff := range effects {
		if isAccountCacheWriteEffect(eff) {
			continue
		}
		dst = append(dst, eff)
	}
	return dst
}

func (c *Core) decorateEffects(
	effects []*corev1.Effect,
	workflowMeta map[uint64]security.WorkflowMeta,
	notifyOutcomes map[uint64]security.NotifyOutcome,
	bootErr security.BootstrapErrorMeta,
	nowMs int64,
) {
	if len(effects) == 0 {
		return
	}
	screens.DecorateSecurityEffects(effects, workflowMeta, notifyOutcomes, bootErr, nowMs)
	decorateSessionImageEffects(effects, c.m.state.World.Connection == lists.ConnConnected)
	decorateTerminalStateEffects(effects)
}

func decorateSessionImageEffects(effects []*corev1.Effect, connected bool) {
	for _, eff := range effects {
		img := eff.GetMedia().GetSessionImageLoaded()
		if img == nil {
			continue
		}
		if img.Status == corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_OK {
			if img.MimeType == "" {
				img.MimeType = images.FormatMime(img.Format)
			}
			continue
		}
		switch img.Status {
		case corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_EXPIRED:
			img.NoteText = text.Msg(text.KeyImageOriginalExpired)
			img.CanRetry = false
		case corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_MISSING:
			img.NoteText = text.Msg(text.KeyImageOriginalNotUploaded)
			img.CanRetry = false
		case corev1.SessionImageLoadStatus_SESSION_IMAGE_LOAD_STATUS_BAD:
			if img.ErrorText == nil {
				switch {
				case img.RetiredHistory || img.ErrorCode == "retired_history":
					img.ErrorText = text.Msg(text.KeyErrorsThisHistoryUsesAnOldEncryptionFormatAndCan)
				case img.ErrorCode == "format_mismatch":
					img.ErrorText = text.Msg(text.KeyErrorsImageContentDoesNotMatchItsFormat)
				case img.ErrorCode == "lease":
					img.ErrorText = text.Msg(text.KeyErrorsRemoteControlExpiredSavingChangesSessionControlAndNew)
				case img.ErrorCode == "unavailable":
					img.ErrorText = text.Msg(text.KeyErrorsWaitingForTheOwningComputerToUpdateTheCurrentRemote)
				default:
					img.ErrorText = text.Msg(text.KeyErrorsInvalidCiphertextSignatureKeyOrContentVerificationFailed)
				}
			}
			if img.RetiredHistory || img.ErrorCode == "retired_history" {
				img.NoteText = img.ErrorText
			} else {
				img.NoteText = text.Msg(text.KeyImageVerifyFailedReason, text.ArgText("reason", img.ErrorText))
			}
			img.CanRetry = false
		default:
			if img.ErrorText == nil {
				switch img.ErrorCode {
				case "not_found":
					img.ErrorText = text.Msg(text.KeyCommonCannotFindThisSession)
				case "deadline_exceeded", "timeout":
					img.ErrorText = text.Msg(text.KeyErrorsConnectionTimedOut)
				case "network", "unavailable", "unresolved_host":
					img.ErrorText = text.Msg(text.KeyConnectionNoServer)
				case "unauthenticated", "permission_denied":
					img.ErrorText = text.Msg(text.KeyErrorsTheServerDoesNotRecognizeThisDeviceItMay)
				default:
					img.ErrorText = text.Msg(text.KeyErrorsCommandFailed)
				}
			}
			if !connected || img.ErrorCode == "offline" {
				img.NoteText = text.Msg(text.KeyImageLoadConnected)
				img.CanRetry = false
			} else {
				img.NoteText = text.Msg(text.KeyImageDownloadFailedReason, text.ArgText("reason", img.ErrorText))
				img.CanRetry = true
			}
		}
	}
}

func decorateTerminalStateEffects(effects []*corev1.Effect) {
	for _, eff := range effects {
		st := eff.GetTransport().GetTerminalStateChanged()
		if st == nil {
			continue
		}
		reason := st.Reason
		if st.ReasonText == nil {
			switch st.State {
			case corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_REBUILD:
				st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionClosed)
			case corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED:
				switch reason {
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_CONFLICT:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalFramesAreOutOfOrder)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_REPLAY_OVERFLOW:
					st.ReasonText = text.Msg(text.KeyTerminalReplayOverflow)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_OUTPUT_BACKLOG:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalOutputBacklogReconnectForTheLatestDisplay)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_INPUT_BACKLOG:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalInputBacklogReconnect)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_NOT_FOUND:
					st.ReasonText = text.Msg(text.KeyCommonCannotFindThisSession)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_CANCELED:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionCanceled)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_CLOSED:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionClosed)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_SOCKET_ERROR:
					if st.OpenSettled && !st.OpenOk {
						st.ReasonText = text.Msg(text.KeyErrorsCannotConnectToTerminal)
					} else {
						st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionDropped)
					}
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_TIMEOUT:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionTimedOutReconnect)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_LEASE_EXPIRED:
					st.ReasonText = text.Msg(text.KeyErrorsRemoteControlExpiredSavingChangesSessionControlAndNew)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_UNAVAILABLE:
					st.ReasonText = text.Msg(text.KeyErrorsWaitingForTheOwningComputerToUpdateTheCurrentRemote)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_INVALID:
					st.ReasonText = text.Msg(text.KeyErrorsInvalidCiphertextSignatureKeyOrContentVerificationFailed)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_PROTOCOL_MISMATCH:
					st.ReasonText = text.Msg(text.KeyTerminalProtocolMismatch)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_SESSION_EXITED:
					st.ReasonText = text.Msg(text.KeyTerminalSessionEnded)
				case corev1.TerminalStateReason_TERMINAL_STATE_REASON_TERMINAL_CLOSED:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionClosed)
				default:
					st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionDropped)
				}
			}
		} else if st.State == corev1.TerminalLifecycleState_TERMINAL_LIFECYCLE_STATE_CLOSED &&
			reason == corev1.TerminalStateReason_TERMINAL_STATE_REASON_SOCKET_ERROR && st.ReasonText.Key == "" && st.ReasonText.Literal != "" {
			rawLiteral := st.ReasonText.Literal
			st.ReasonText = text.Msg(text.KeyErrorsTerminalConnectionDroppedReason, text.Str("reason", rawLiteral))
			if st.OpenError != nil && st.OpenError.Key == "" && st.OpenError.Literal == rawLiteral {
				st.OpenError = st.ReasonText
			}
		}
		if st.OpenSettled && !st.OpenOk && st.OpenError == nil {
			st.OpenError = st.ReasonText
		}
	}
}
