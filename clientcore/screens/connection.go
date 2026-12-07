package screens

import (
	"github.com/Lewin671/remote-agent/clientcore/domain/world"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

// BuildConnection constructs the ConnectionViewModel from world state and the
// engine's current sync snapshot, sharing buildSyncConnBanner as the single
// source of truth for connection banner presentation.
func BuildConnection(st *State, sv *world.SyncState) *corev1.ConnectionViewModel {
	if st == nil {
		st = NewState(nil)
	}
	if sv == nil {
		sv = &world.SyncState{}
	}

	protoConn := sv.Connection
	if protoConn == corev1.ConnState_CONN_STATE_UNSPECIFIED {
		protoConn = mapSessionConnState(st.World.Connection)
	}

	details := &corev1.ConnectionServerDetailsView{
		ReasonText: sv.ConnectionReason,
	}
	if sv.SecurityLoaded && sv.DisconnectedAtMs > 0 {
		details.DisconnectedDurationText = formatRelativeTime(sv.DisconnectedAtMs, st.Cal)
	}

	banner := buildSyncConnBanner(sv, nil)
	if banner == nil {
		if skew := clockSkewNoticeText(st.World.AccountClockSkewed || sv.AccountClockSkewed); !text.IsEmpty(skew) {
			banner = &corev1.ConnBannerView{
				Kind:    corev1.ConnBannerKind_CONN_BANNER_KIND_CLOCK_SKEW,
				Visible: true,
				Text:    skew,
			}
		}
	}

	return &corev1.ConnectionViewModel{
		State:              protoConn,
		Connected:          protoConn == corev1.ConnState_CONN_STATE_CONNECTED && !sv.Removed,
		Removed:            sv.Removed || st.Removed,
		DisplayGrace:       sv.DisplayGrace || st.DisplayGrace,
		LiveLoaded:         sv.LiveLoaded,
		LeaseRenewalAdvice: sv.LeaseRenewalAdvice,
		Banner:             banner,
		ServerDetails:      details,
	}
}

// clockSkewNoticeText is the one place that words "this device's clock is
// behind the account state" for the home banner and the connection strip.
func clockSkewNoticeText(skewed bool) *corev1.Text {
	if !skewed {
		return nil
	}
	return text.Msg(text.KeyErrorsThisDeviceSClockIsBehindTheAccountState)
}
