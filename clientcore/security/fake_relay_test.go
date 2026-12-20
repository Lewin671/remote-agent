package security

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"

	"github.com/Lewin671/remote-agent/clientcore/pqverify"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	v1 "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

type fakePairingRow struct {
	id             string
	code           string
	accountID      string
	initiator      string
	approverEd     []byte
	pairingVersion uint32
	commit         []byte
	expiresMs      int64
	state          v1.PairingState
	joinerPub      []byte
	joinerKemEnc   []byte
	joinerNonce    []byte
	joinerKind     v1.DeviceKind
	candEd         []byte
	candX          []byte
	candMLKEM      []byte
	candToken      string
	initPub        []byte
	initNonce      []byte
	trust          []byte
	payload        *v1.Envelope
	joinerMeta     *v1.Envelope
	approval       []byte
	appSig         []byte
	appPQSig       []byte
}

type fakeRecoveryRow struct {
	id           string
	accountID    string
	stmt         devicesec.RecoveryStatement
	target       devicesec.State
	newRecEd     []byte
	newAuthMLKEM []byte
	readyMs      int64
	rejected     bool
	completed    bool
}

type fakeRelay struct {
	mu           sync.Mutex
	nowMs        int64
	powBits      uint32
	challengeSeq int

	accounts        map[string][]byte // accountID -> accountPub
	devices         map[string]*v1.Device
	devicePubs      map[string][]byte
	deviceMLKEM     map[string][]byte
	deviceMLDSA     map[string][]byte
	devicePQBindSeq map[string]uint64
	devicePQBindSig map[string][]byte
	deviceAcct      map[string]string
	removedDevices  map[string]bool
	machines        map[string]map[string]bool // accountID -> machineID -> exists
	states          map[string][]*v1.SecurityState
	leases          map[string][]byte
	prefs           map[string]*v1.AccountPrefsObject
	tokens          map[string]string // token -> deviceID
	loginChal       map[string]string // chalHex -> deviceID

	pairings   map[string]*fakePairingRow
	byPairCode map[string]*fakePairingRow

	recChals   map[string]bool
	recoveries map[string]*fakeRecoveryRow

	pqUnsupported bool
	// tamperRevealed edits every GetPairing response served once the initiator has revealed r_I.
	tamperRevealed       func(*v1.GetPairingResponse)
	forceApproveNotFound bool
	bumpMetaOnPutOnce    bool
	failNextMethod       corev1.RelayRpcMethod
	failNextCode         int32
}

func newFakeRelay(nowMs int64) *fakeRelay {
	return &fakeRelay{
		nowMs:           nowMs,
		accounts:        make(map[string][]byte),
		devices:         make(map[string]*v1.Device),
		devicePubs:      make(map[string][]byte),
		deviceMLKEM:     make(map[string][]byte),
		deviceMLDSA:     make(map[string][]byte),
		devicePQBindSeq: make(map[string]uint64),
		devicePQBindSig: make(map[string][]byte),
		deviceAcct:      make(map[string]string),
		removedDevices:  make(map[string]bool),
		machines:        make(map[string]map[string]bool),
		states:          make(map[string][]*v1.SecurityState),
		leases:          make(map[string][]byte),
		prefs:           make(map[string]*v1.AccountPrefsObject),
		tokens:          make(map[string]string),
		loginChal:       make(map[string]string),
		pairings:        make(map[string]*fakePairingRow),
		byPairCode:      make(map[string]*fakePairingRow),
		recChals:        make(map[string]bool),
		recoveries:      make(map[string]*fakeRecoveryRow),
	}
}

func (r *fakeRelay) addMachine(acctID string, m devicesec.Member) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.machines[acctID] == nil {
		r.machines[acctID] = make(map[string]bool)
	}
	r.machines[acctID][m.ID] = true
	r.deviceAcct[m.ID] = acctID
	r.devicePubs[m.ID] = slices.Clone(m.EdPublic[:])
	r.devices[m.ID] = &v1.Device{
		Id:   m.ID,
		Kind: v1.DeviceKind_DEVICE_KIND_MACHINE,
	}
}

func (r *fakeRelay) chainPQKeysLocked(acctID string) (devicesec.ChainPQKeys, error) {
	var pqKeys devicesec.ChainPQKeys
	for _, ss := range r.states[acctID] {
		s, err := devicesec.ParseState(ss.State)
		if err != nil {
			return devicesec.ChainPQKeys{}, err
		}
		if err := pqKeys.Advance(s); err != nil {
			return devicesec.ChainPQKeys{}, err
		}
	}
	return pqKeys, nil
}

func (r *fakeRelay) appendStateLocked(acctID string, sBytes []byte) *rpcError {
	st, err := devicesec.ParseState(sBytes)
	if err != nil {
		return &rpcError{code: connectCodeInvalidArgument, msg: err.Error()}
	}
	if st.Core.IsPQ() && r.pqUnsupported {
		return &rpcError{code: connectCodeInvalidArgument, msg: "pq unsupported"}
	}
	cur := r.states[acctID]
	if len(cur) == 0 {
		if st.Core.Epoch != 1 {
			return &rpcError{code: connectCodeFailedPrecondition, msg: "expected genesis"}
		}
		if _, err := st.Pin(); err != nil {
			return &rpcError{code: connectCodeInvalidArgument, msg: err.Error()}
		}
	} else {
		parent, err := devicesec.ParseState(cur[len(cur)-1].State)
		if err != nil {
			return &rpcError{code: connectCodeUnknown, msg: err.Error()}
		}
		pqKeys, err := r.chainPQKeysLocked(acctID)
		if err != nil {
			return &rpcError{code: connectCodeUnknown, msg: err.Error()}
		}
		if err := devicesec.VerifyTransitionWithPQ(parent, st, nil, &pqKeys); err != nil {
			return &rpcError{code: connectCodeFailedPrecondition, msg: err.Error()}
		}
		if rec := r.recoveries[acctID]; rec != nil && !rec.completed && !rec.rejected {
			rec.rejected = true
		}
		for _, rem := range st.Core.Removed {
			if r.deviceAcct[rem] == acctID {
				delete(r.devices, rem)
				delete(r.deviceMLKEM, rem)
				delete(r.deviceMLDSA, rem)
				r.removedDevices[rem] = true
			}
		}
	}
	r.states[acctID] = append(cur, &v1.SecurityState{State: slices.Clone(sBytes)})
	return nil
}

func (r *fakeRelay) auth(token string) (string, string, *rpcError) {
	if token == "" {
		return "", "", &rpcError{code: connectCodeUnauthenticated, msg: "missing token"}
	}
	devID, ok := r.tokens[token]
	if !ok {
		return "", "", &rpcError{code: connectCodeUnauthenticated, msg: "invalid token"}
	}
	if r.removedDevices[devID] {
		return "", "", &rpcError{code: connectCodePermissionDenied, msg: "removed"}
	}
	return devID, r.deviceAcct[devID], nil
}

func (r *fakeRelay) isAuthorityLocked(acctID, devID string) bool {
	cur := r.states[acctID]
	if len(cur) == 0 {
		return false
	}
	head, err := devicesec.ParseState(cur[len(cur)-1].State)
	if err != nil {
		return false
	}
	return head.Core.AuthorityID == devID
}

func (r *fakeRelay) call(method corev1.RelayRpcMethod, token string, reqBytes []byte) ([]byte, *rpcError) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.failNextMethod == method {
		r.failNextMethod = corev1.RelayRpcMethod_RELAY_RPC_METHOD_UNSPECIFIED
		code := r.failNextCode
		if code == 0 {
			code = connectCodeUnavailable
		}
		return nil, &rpcError{code: code, msg: "injected", network: code == connectCodeUnavailable}
	}

	if field, ok := relayVersionField[method]; ok {
		if got := readVarintField(reqBytes, field); got != uint64(testRelayVersion) {
			return nil, &rpcError{code: connectCodeInvalidArgument, msg: fmt.Sprintf("relay version %d, want %d", got, testRelayVersion)}
		}
	}

	switch method {
	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SIGNUP_CHALLENGE:
		ch := make([]byte, 32)
		_, _ = rand.Read(ch)
		return mustMarshal(&v1.GetSignupChallengeResponse{
			Challenge:      ch,
			DifficultyBits: uint32(r.powBits),
			ExpiresMs:      r.nowMs + 60_000,
		}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_REGISTER_DEVICE:
		var req v1.RegisterDeviceRequest
		if err := proto.Unmarshal(reqBytes, &req); err != nil {
			return nil, &rpcError{code: connectCodeInvalidArgument, msg: err.Error()}
		}
		var reg v1.DeviceRegistration
		if err := proto.Unmarshal(req.Registration, &reg); err != nil || len(reg.AccountPublicKey) != 32 || len(reg.DevicePublicKey) != 32 {
			return nil, &rpcError{code: connectCodeInvalidArgument, msg: "bad registration"}
		}
		acctID := devicesec.ID(reg.AccountPublicKey)
		devID := devicesec.ID(reg.DevicePublicKey)
		if _, exists := r.accounts[acctID]; !exists {
			if r.powBits > 0 {
				if req.SignupProof == nil || len(req.SignupProof.Challenge) == 0 {
					return nil, &rpcError{code: connectCodeFailedPrecondition, msg: "pow required"}
				}
				buf := append(slices.Clone(req.SignupProof.Challenge), req.SignupProof.Nonce...)
				sum := sha256.Sum256(buf)
				for bit := range r.powBits {
					if (sum[bit>>3] & (128 >> (bit & 7))) != 0 {
						return nil, &rpcError{code: connectCodeFailedPrecondition, msg: "bad pow"}
					}
				}
			}
			signMsg := append([]byte(registerContext), req.Registration...)
			if !ed25519.Verify(reg.AccountPublicKey, signMsg, req.Signature) {
				return nil, &rpcError{code: connectCodePermissionDenied, msg: "bad root sig"}
			}
			r.accounts[acctID] = slices.Clone(reg.AccountPublicKey)
		} else {
			if len(req.Approval) == 0 {
				return nil, &rpcError{code: connectCodePermissionDenied, msg: "missing approval"}
			}
			ap, err := VerifyPairApproval(req.Approval, req.ApprovalSignature)
			if err != nil || ap.AccountId != acctID || !bytes.Equal(ap.CandidateDevicePublicKey, reg.DevicePublicKey) {
				return nil, &rpcError{code: connectCodePermissionDenied, msg: "bad approval"}
			}
			if cur := r.states[acctID]; len(cur) > 0 {
				head, _ := devicesec.ParseState(cur[len(cur)-1].State)
				if head.Core.IsPQ() {
					pqKeys, _ := r.chainPQKeysLocked(acctID)
					if len(pqKeys.AuthorityPQPub) != devicesec.MLDSA65PublicKeySize ||
						!pqverify.Verify(pqKeys.AuthorityPQPub, req.Approval, devicesec.PQPairApprovalCtx, req.ApprovalPqSignature) {
						return nil, &rpcError{code: connectCodePermissionDenied, msg: "bad approval pq sig"}
					}
				}
			}
		}
		delete(r.removedDevices, devID)
		r.deviceAcct[devID] = acctID
		r.devicePubs[devID] = slices.Clone(reg.DevicePublicKey)
		r.devices[devID] = &v1.Device{Id: devID, Kind: reg.Kind}
		if len(req.DeviceMlkemPublicKey) == devicesec.MLKEM768PublicKeySize {
			r.deviceMLKEM[devID] = slices.Clone(req.DeviceMlkemPublicKey)
		}
		return mustMarshal(&v1.RegisterDeviceResponse{DeviceId: devID}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_DEVICE_PQ_KEYS:
		if r.pqUnsupported {
			return nil, oldRelayUnknownMethodError()
		}
		devID, acctID, aErr := r.auth(token)
		if aErr != nil {
			return nil, aErr
		}
		var req v1.PutDevicePQKeysRequest
		if err := proto.Unmarshal(reqBytes, &req); err != nil {
			return nil, &rpcError{code: connectCodeInvalidArgument, msg: err.Error()}
		}
		if len(req.MlkemPublicKey) != devicesec.MLKEM768PublicKeySize {
			return nil, &rpcError{code: connectCodeInvalidArgument, msg: "bad mlkem"}
		}
		if len(req.MldsaPublicKey) != 0 && len(req.MldsaPublicKey) != devicesec.MLDSA65PublicKeySize {
			return nil, &rpcError{code: connectCodeInvalidArgument, msg: "bad mldsa"}
		}
		if req.PqBindSeq == 0 || req.PqBindSeq <= r.devicePQBindSeq[devID] {
			return nil, &rpcError{code: connectCodeFailedPrecondition, msg: "stale pq_bind_seq"}
		}
		cur := r.states[acctID]
		if len(cur) == 0 {
			return nil, &rpcError{code: connectCodeFailedPrecondition, msg: "no states"}
		}
		head, _ := devicesec.ParseState(cur[len(cur)-1].State)
		m, ok := head.Core.Member(devID)
		if !ok {
			return nil, &rpcError{code: connectCodePermissionDenied, msg: "not member"}
		}
		msg := devicesec.PQBindSigningBytes(acctID, devID, m.XPublic, req.PqBindSeq, req.MlkemPublicKey, req.MldsaPublicKey)
		if !ed25519.Verify(m.EdPublic[:], msg, req.BindSignature) {
			return nil, &rpcError{code: connectCodePermissionDenied, msg: "bad pq bind sig"}
		}
		r.deviceMLKEM[devID] = slices.Clone(req.MlkemPublicKey)
		r.deviceMLDSA[devID] = slices.Clone(req.MldsaPublicKey)
		r.devicePQBindSeq[devID] = req.PqBindSeq
		r.devicePQBindSig[devID] = slices.Clone(req.BindSignature)
		return nil, nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_CHALLENGE:
		var req v1.GetChallengeRequest
		if err := proto.Unmarshal(reqBytes, &req); err != nil {
			return nil, &rpcError{code: connectCodeInvalidArgument, msg: err.Error()}
		}
		ch := make([]byte, 32)
		r.challengeSeq++
		ch[0] = byte(r.challengeSeq >> 8)
		ch[1] = byte(r.challengeSeq)
		r.loginChal[hex.EncodeToString(ch)] = req.DeviceId
		return mustMarshal(&v1.GetChallengeResponse{Challenge: ch}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN:
		var req v1.LoginRequest
		if err := proto.Unmarshal(reqBytes, &req); err != nil {
			return nil, &rpcError{code: connectCodeInvalidArgument, msg: err.Error()}
		}
		devID := req.DeviceId
		pub := r.devicePubs[devID]
		if r.devices[devID] == nil || len(pub) != 32 || r.removedDevices[devID] {
			return nil, &rpcError{code: connectCodePermissionDenied, msg: "unknown or removed device"}
		}
		if r.loginChal[hex.EncodeToString(req.Challenge)] != devID {
			return nil, &rpcError{code: connectCodePermissionDenied, msg: "bad challenge"}
		}
		msg := append([]byte(loginContext), req.Challenge...)
		if !ed25519.Verify(pub, msg, req.Signature) {
			return nil, &rpcError{code: connectCodePermissionDenied, msg: "bad sig"}
		}
		tok := "tok-" + devID + "-" + hex.EncodeToString(req.Challenge[:4])
		r.tokens[tok] = devID
		return mustMarshal(&v1.LoginResponse{Token: tok, ExpiresMs: r.nowMs + 7*dayMs}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PIN_SECURITY_DOMAIN:
		devID, acctID, aErr := r.auth(token)
		if aErr != nil {
			return nil, aErr
		}
		var req v1.PinSecurityDomainRequest
		if err := proto.Unmarshal(reqBytes, &req); err != nil {
			return nil, &rpcError{code: connectCodeInvalidArgument, msg: err.Error()}
		}
		gen, err := devicesec.ParseState(req.GenesisState)
		if err != nil || gen.Core.Account != acctID || gen.Core.AuthorityID != devID {
			return nil, &rpcError{code: connectCodePermissionDenied, msg: "bad genesis"}
		}
		if len(r.states[acctID]) == 0 {
			if rErr := r.appendStateLocked(acctID, req.GenesisState); rErr != nil {
				return nil, rErr
			}
		}
		return nil, nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_SECURITY_STATE:
		devID, acctID, aErr := r.auth(token)
		if aErr != nil {
			return nil, aErr
		}
		var req v1.PutSecurityStateRequest
		if err := proto.Unmarshal(reqBytes, &req); err != nil {
			return nil, &rpcError{code: connectCodeInvalidArgument, msg: err.Error()}
		}
		for _, ss := range req.States {
			if !r.isAuthorityLocked(acctID, devID) {
				return nil, &rpcError{code: connectCodePermissionDenied, msg: "not authority"}
			}
			st, err := devicesec.ParseState(ss.State)
			if err != nil {
				return nil, &rpcError{code: connectCodeInvalidArgument, msg: err.Error()}
			}
			if len(r.states[acctID]) > 0 {
				curHead, _ := devicesec.ParseState(r.states[acctID][len(r.states[acctID])-1].State)
				if st.Core.Epoch <= curHead.Core.Epoch {
					continue
				}
			}
			if rErr := r.appendStateLocked(acctID, ss.State); rErr != nil {
				return nil, rErr
			}
		}
		if len(req.Lease) > 0 {
			if len(r.states[acctID]) == 0 {
				return nil, &rpcError{code: connectCodeFailedPrecondition, msg: "no states"}
			}
			headBytes := r.states[acctID][len(r.states[acctID])-1].State
			head, _ := devicesec.ParseState(headBytes)
			if head.Core.AuthorityID != devID {
				return nil, &rpcError{code: connectCodePermissionDenied, msg: "not authority for lease"}
			}
			l, err := devicesec.ParseLease(req.Lease)
			pqKeys, _ := r.chainPQKeysLocked(acctID)
			if err != nil || l.VerifyPQ(head, pqKeys.AuthorityPQPub) != nil {
				return nil, &rpcError{code: connectCodeInvalidArgument, msg: "bad lease"}
			}
			r.leases[acctID] = slices.Clone(req.Lease)
		}
		cur := r.states[acctID]
		headBytes := cur[len(cur)-1].State
		head, _ := devicesec.ParseState(headBytes)
		return mustMarshal(&v1.PutSecurityStateResponse{HeadEpoch: head.Core.Epoch, Head: headBytes}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_SECURITY_STATES:
		devID, acctID, aErr := r.auth(token)
		if aErr != nil {
			return nil, aErr
		}
		var req v1.GetSecurityStatesRequest
		_ = proto.Unmarshal(reqBytes, &req)
		all := r.states[acctID]
		var slice []*v1.SecurityState
		for idx, ss := range all {
			st, _ := devicesec.ParseState(ss.State)
			if st.Core.Epoch > req.AfterEpoch {
				stateBytes := ss.State
				if st.Core.IsPQ() {
					keepID := ""
					if idx == len(all)-1 {
						keepID = devID
					}
					if tb, err := st.TrimGrants(keepID).MarshalBinary(); err == nil {
						stateBytes = tb
					}
				}
				slice = append(slice, &v1.SecurityState{State: stateBytes, Recovery: ss.Recovery})
				if req.Limit > 0 && len(slice) >= int(req.Limit) {
					break
				}
			}
		}
		var headEpoch uint64
		var headState devicesec.State
		var hasHeadState bool
		if len(all) > 0 {
			h, hErr := devicesec.ParseState(all[len(all)-1].State)
			if hErr == nil {
				headEpoch = h.Core.Epoch
				headState = h
				hasHeadState = true
			}
		}
		var recPending bool
		var recReady int64
		if rec := r.recoveries[acctID]; rec != nil && !rec.completed && !rec.rejected {
			recPending = true
			recReady = max(0, rec.readyMs)
		}
		resp := &v1.GetSecurityStatesResponse{
			States:          slice,
			HeadEpoch:       headEpoch,
			RecoveryPending: recPending,
			RecoveryReadyMs: uint64(recReady),
		}
		if lease := r.leases[acctID]; len(lease) > 0 && hasHeadState {
			pqKeys, _ := r.chainPQKeysLocked(acctID)
			if l, err := devicesec.ParseLease(lease); err == nil && l.VerifyPQ(headState, pqKeys.AuthorityPQPub) == nil {
				resp.Lease = lease
			}
		}
		return mustMarshal(resp), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_CREATE_PAIRING:
		devID, acctID, aErr := r.auth(token)
		if aErr != nil {
			return nil, aErr
		}
		if !r.isAuthorityLocked(acctID, devID) {
			return nil, &rpcError{code: connectCodePermissionDenied, msg: "not authority"}
		}
		var req v1.CreatePairingRequest
		_ = proto.Unmarshal(reqBytes, &req)
		commit := req.Commit
		if len(commit) != 32 {
			return nil, &rpcError{code: connectCodeInvalidArgument, msg: "bad commit"}
		}
		pid := devicesec.ID(append([]byte("pair-id"), commit[:25]...))
		code := "12345678"
		for r.byPairCode[code] != nil {
			code = u64Str(uint64(len(r.pairings) + 12345679))
		}
		row := &fakePairingRow{
			id:             pid,
			code:           code,
			accountID:      acctID,
			initiator:      devID,
			approverEd:     slices.Clone(r.devicePubs[devID]),
			pairingVersion: req.PairingVersion,
			commit:         slices.Clone(commit),
			initPub:        slices.Clone(req.InitiatorPublic),
			trust:          slices.Clone(req.Trust),
			expiresMs:      r.nowMs + 5*60*1000,
			state:          v1.PairingState_PAIRING_STATE_OPEN,
		}
		r.pairings[pid] = row
		r.byPairCode[code] = row
		return mustMarshal(&v1.CreatePairingResponse{
			PairingId:         pid,
			Code:              code,
			ExpiresMs:         row.expiresMs,
			ApproverPublicKey: row.approverEd,
		}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PEEK_PAIRING:
		var req v1.PeekPairingRequest
		_ = proto.Unmarshal(reqBytes, &req)
		row := r.byPairCode[req.Code]
		if row == nil || row.state == v1.PairingState_PAIRING_STATE_CANCELED {
			return nil, &rpcError{code: connectCodeNotFound, msg: "no pairing"}
		}
		return mustMarshal(&v1.PeekPairingResponse{
			PairingId:       row.id,
			Commit:          row.commit,
			PairingVersion:  row.pairingVersion,
			InitiatorPublic: row.initPub,
			Trust:           row.trust,
		}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_JOIN_PAIRING:
		var req v1.JoinPairingRequest
		_ = proto.Unmarshal(reqBytes, &req)
		row := r.byPairCode[req.Code]
		if row == nil || row.state != v1.PairingState_PAIRING_STATE_OPEN {
			return nil, &rpcError{code: connectCodeFailedPrecondition, msg: "not open"}
		}
		row.state = v1.PairingState_PAIRING_STATE_JOINED
		row.joinerPub = slices.Clone(req.JoinerPublic)
		row.joinerKemEnc = slices.Clone(req.JoinerKemEnc)
		row.joinerNonce = slices.Clone(req.JoinerNonce)
		row.joinerKind = req.JoinerKind
		row.candEd = slices.Clone(req.DevicePublicKey)
		row.candX = slices.Clone(req.DeviceHpkePublicKey)
		row.candMLKEM = slices.Clone(req.DeviceMlkemPublicKey)
		row.candToken = "cand-" + row.id
		return mustMarshal(&v1.JoinPairingResponse{
			PairingId:      row.id,
			Commit:         row.commit,
			CandidateToken: row.candToken,
		}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_REVEAL_PAIRING:
		devID, _, aErr := r.auth(token)
		if aErr != nil {
			return nil, aErr
		}
		var req v1.RevealPairingRequest
		_ = proto.Unmarshal(reqBytes, &req)
		row := r.pairings[req.PairingId]
		if row == nil || row.initiator != devID {
			return nil, &rpcError{code: connectCodeNotFound, msg: "no pairing"}
		}
		if len(req.InitiatorPublic) > 0 {
			row.initPub = slices.Clone(req.InitiatorPublic)
		}
		row.initNonce = slices.Clone(req.InitiatorNonce)
		if len(req.Trust) > 0 {
			row.trust = slices.Clone(req.Trust)
		}
		row.state = v1.PairingState_PAIRING_STATE_REVEALED
		return nil, nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_APPROVE_PAIRING:
		devID, _, aErr := r.auth(token)
		if aErr != nil {
			return nil, aErr
		}
		var req v1.ApprovePairingRequest
		_ = proto.Unmarshal(reqBytes, &req)
		if r.forceApproveNotFound {
			r.forceApproveNotFound = false
			return nil, &rpcError{code: connectCodeNotFound, msg: "expired"}
		}
		row := r.pairings[req.PairingId]
		if row == nil || row.initiator != devID {
			return nil, &rpcError{code: connectCodeNotFound, msg: "no pairing"}
		}
		if row.state == v1.PairingState_PAIRING_STATE_DELIVERED {
			return nil, nil
		}
		if row.state == v1.PairingState_PAIRING_STATE_APPROVED && bytes.Equal(row.approval, req.Approval) && bytes.Equal(row.appSig, req.ApprovalSignature) && bytes.Equal(row.appPQSig, req.ApprovalPqSignature) {
			return nil, nil
		}
		if req.Payload != nil {
			row.payload = req.Payload
		}
		row.approval = slices.Clone(req.Approval)
		row.appSig = slices.Clone(req.ApprovalSignature)
		row.appPQSig = slices.Clone(req.ApprovalPqSignature)
		row.state = v1.PairingState_PAIRING_STATE_APPROVED
		return nil, nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_PAIRING:
		var req v1.GetPairingRequest
		_ = proto.Unmarshal(reqBytes, &req)
		row := r.pairings[req.PairingId]
		if row == nil {
			return nil, &rpcError{code: connectCodeNotFound, msg: "no pairing"}
		}
		initiator := false
		if req.CandidateToken != "" {
			if req.CandidateToken != row.candToken {
				return nil, &rpcError{code: connectCodePermissionDenied, msg: "bad token"}
			}
			if req.JoinerMeta != nil && row.joinerMeta == nil && (row.state == v1.PairingState_PAIRING_STATE_REVEALED || len(row.initPub) > 0) {
				row.joinerMeta = proto.CloneOf(req.JoinerMeta)
			}
			if req.Received {
				row.payload = nil
				row.joinerMeta = nil
				row.state = v1.PairingState_PAIRING_STATE_DELIVERED
			}
		} else {
			devID, _, aErr := r.auth(token)
			if aErr != nil || devID != row.initiator {
				return nil, &rpcError{code: connectCodePermissionDenied, msg: "unauthorized"}
			}
			initiator = true
		}
		resp := &v1.GetPairingResponse{
			State:                row.state,
			Commit:               row.commit,
			JoinerPublic:         row.joinerPub,
			JoinerKemEnc:         row.joinerKemEnc,
			JoinerKind:           row.joinerKind,
			InitiatorPublic:      row.initPub,
			Payload:              row.payload,
			DevicePublicKey:      row.candEd,
			DeviceHpkePublicKey:  row.candX,
			Trust:                row.trust,
			PairingVersion:       row.pairingVersion,
			InitiatorNonce:       row.initNonce,
			JoinerNonce:          row.joinerNonce,
			DeviceMlkemPublicKey: row.candMLKEM,
		}
		if initiator && row.joinerMeta != nil {
			resp.JoinerMeta = row.joinerMeta
		}
		if r.tamperRevealed != nil && len(row.initNonce) > 0 {
			r.tamperRevealed(resp)
		}
		return mustMarshal(resp), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_CANCEL_PAIRING:
		var req v1.CancelPairingRequest
		_ = proto.Unmarshal(reqBytes, &req)
		if row := r.pairings[req.PairingId]; row != nil {
			row.state = v1.PairingState_PAIRING_STATE_CANCELED
			delete(r.byPairCode, row.code)
		}
		return nil, nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_DEVICES:
		_, acctID, aErr := r.auth(token)
		if aErr != nil {
			return nil, aErr
		}
		var req v1.ListDevicesRequest
		_ = proto.Unmarshal(reqBytes, &req)
		var devs []*v1.Device
		for id, d := range r.devices {
			if r.deviceAcct[id] == acctID {
				cp := proto.CloneOf(d)
				if req.IncludePqKeys {
					cp.MlkemPublicKey = slices.Clone(r.deviceMLKEM[id])
					cp.MldsaPublicKey = slices.Clone(r.deviceMLDSA[id])
					cp.PqBindSeq = r.devicePQBindSeq[id]
					cp.PqBindSignature = slices.Clone(r.devicePQBindSig[id])
				}
				devs = append(devs, cp)
			}
		}
		return mustMarshal(&v1.ListDevicesResponse{Devices: devs, PqStateSupported: !r.pqUnsupported}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_LIST_MACHINES:
		_, acctID, aErr := r.auth(token)
		if aErr != nil {
			return nil, aErr
		}
		var ms []*v1.Machine
		for mid, ok := range r.machines[acctID] {
			if ok {
				ms = append(ms, &v1.Machine{Id: mid})
			}
		}
		return mustMarshal(&v1.ListMachinesResponse{Machines: ms}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_DEVICE_META:
		_, acctID, aErr := r.auth(token)
		if aErr != nil {
			return nil, aErr
		}
		var req v1.PutDeviceMetaRequest
		_ = proto.Unmarshal(reqBytes, &req)
		dev := r.devices[req.DeviceId]
		if dev == nil || r.deviceAcct[req.DeviceId] != acctID {
			return nil, &rpcError{code: connectCodeNotFound, msg: "no device"}
		}
		if r.bumpMetaOnPutOnce {
			r.bumpMetaOnPutOnce = false
			dev.MetaRevision++
		}
		applied := req.ExpectedRevision == dev.MetaRevision
		if applied && req.Meta != nil {
			dev.Meta = req.Meta
			dev.MetaRevision++
		}
		return mustMarshal(&v1.PutDeviceMetaResponse{Applied: applied}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_DELETE_MACHINE_RECORDS:
		devID, acctID, aErr := r.auth(token)
		if aErr != nil {
			return nil, aErr
		}
		if !r.isAuthorityLocked(acctID, devID) {
			return nil, &rpcError{code: connectCodePermissionDenied, msg: "not authority"}
		}
		var req v1.DeleteMachineRecordsRequest
		_ = proto.Unmarshal(reqBytes, &req)
		if cur := r.states[acctID]; len(cur) > 0 {
			head, _ := devicesec.ParseState(cur[len(cur)-1].State)
			if head.Core.IsPQ() {
				pqKeys, _ := r.chainPQKeysLocked(acctID)
				headHash, _ := head.Hash()
				msg := devicesec.MachineRecordsDeletionMessage(acctID, req.MachineId, headHash[:], req.Challenge)
				m, _ := head.Core.Member(devID)
				if !ed25519.Verify(m.EdPublic[:], msg, req.Signature) ||
					!pqverify.Verify(pqKeys.AuthorityPQPub, msg, devicesec.PQDeleteMachineCtx, req.PqSignature) {
					return nil, &rpcError{code: connectCodePermissionDenied, msg: "bad delete machine sig"}
				}
			}
		}
		delete(r.machines[acctID], req.MachineId)
		return nil, nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_DELETE_ACCOUNT:
		devID, acctID, aErr := r.auth(token)
		if aErr != nil {
			return nil, aErr
		}
		if !r.isAuthorityLocked(acctID, devID) {
			return nil, &rpcError{code: connectCodePermissionDenied, msg: "not authority"}
		}
		var req v1.DeleteAccountRequest
		_ = proto.Unmarshal(reqBytes, &req)
		if cur := r.states[acctID]; len(cur) > 0 {
			head, _ := devicesec.ParseState(cur[len(cur)-1].State)
			if head.Core.IsPQ() {
				pqKeys, _ := r.chainPQKeysLocked(acctID)
				headHash, _ := head.Hash()
				msg := devicesec.AccountDeletionMessage(acctID, headHash[:], req.Challenge)
				m, _ := head.Core.Member(devID)
				if !ed25519.Verify(m.EdPublic[:], msg, req.Signature) ||
					!pqverify.Verify(pqKeys.AuthorityPQPub, msg, devicesec.PQDeleteAccountCtx, req.PqSignature) {
					return nil, &rpcError{code: connectCodePermissionDenied, msg: "bad delete account sig"}
				}
			}
		}
		delete(r.accounts, acctID)
		delete(r.states, acctID)
		delete(r.leases, acctID)
		delete(r.recoveries, acctID)
		for id, a := range r.deviceAcct {
			if a == acctID {
				r.removedDevices[id] = true
				delete(r.devices, id)
				delete(r.deviceAcct, id)
				delete(r.devicePubs, id)
				delete(r.deviceMLKEM, id)
				delete(r.deviceMLDSA, id)
			}
		}
		return nil, nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_RECOVERY_CHALLENGE:
		ch := make([]byte, 32)
		r.challengeSeq++
		ch[0] = byte(r.challengeSeq >> 8)
		ch[1] = byte(r.challengeSeq)
		r.recChals[hex.EncodeToString(ch)] = true
		return mustMarshal(&v1.GetRecoveryChallengeResponse{Challenge: ch}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_RECOVERY_CONTEXT:
		var req v1.GetRecoveryContextRequest
		_ = proto.Unmarshal(reqBytes, &req)
		recEd, recID, chal, sig := req.RecoveryEd, req.RecoveryId, req.Challenge, req.Signature
		if !r.recChals[hex.EncodeToString(chal)] {
			return nil, &rpcError{code: connectCodePermissionDenied, msg: "bad rec challenge"}
		}
		msg := buildRecoveryContextSignBytes(chal, recEd, recID)
		var acctID string
		var recRow *fakeRecoveryRow
		if recID != "" {
			for _, row := range r.recoveries {
				if row.id == recID {
					recRow = row
					acctID = row.accountID
					break
				}
			}
			if recRow == nil {
				return nil, &rpcError{code: connectCodeNotFound, msg: "no recovery"}
			}
			if !ed25519.Verify(recRow.stmt.NewMember.EdPublic[:], msg, sig) {
				return nil, &rpcError{code: connectCodePermissionDenied, msg: "bad rec sig"}
			}
		} else {
			if len(recEd) != 32 || !ed25519.Verify(recEd, msg, sig) {
				return nil, &rpcError{code: connectCodePermissionDenied, msg: "bad rec key sig"}
			}
			for a, cur := range r.states {
				if len(cur) > 0 {
					head, _ := devicesec.ParseState(cur[len(cur)-1].State)
					if bytes.Equal(head.Core.RecoveryEd[:], recEd) {
						acctID = a
						recRow = r.recoveries[a]
						break
					}
				}
			}
			if acctID == "" {
				return nil, &rpcError{code: connectCodeNotFound, msg: "unknown rec key"}
			}
		}
		memberMLKem := make(map[string][]byte)
		if cur := r.states[acctID]; len(cur) > 0 {
			if head, err := devicesec.ParseState(cur[len(cur)-1].State); err == nil && head.Core.IsPQ() {
				for _, m := range head.Core.Members {
					if pk := r.deviceMLKEM[m.ID]; len(pk) == devicesec.MLKEM768PublicKeySize {
						memberMLKem[m.ID] = slices.Clone(pk)
					}
				}
			}
		}
		resp := &v1.GetRecoveryContextResponse{
			AccountId:             acctID,
			States:                r.states[acctID],
			AccountPublicKey:      r.accounts[acctID],
			MemberMlkemPublicKeys: memberMLKem,
		}
		if recRow != nil {
			switch {
			case recRow.rejected:
				resp.Phase = v1.GetRecoveryContextResponse_PHASE_REJECTED
			case recRow.completed:
				resp.Phase = v1.GetRecoveryContextResponse_PHASE_PUBLISHED
			case r.nowMs < recRow.readyMs:
				resp.Phase = v1.GetRecoveryContextResponse_PHASE_PENDING
			default:
				resp.Phase = v1.GetRecoveryContextResponse_PHASE_READY
			}
			resp.ReadyMs = uint64(max(0, recRow.readyMs))
			resp.RecoveryId = recRow.id
		}
		return mustMarshal(resp), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_SUBMIT_RECOVERY:
		var req v1.SubmitRecoveryRequest
		_ = proto.Unmarshal(reqBytes, &req)
		stmt, err := devicesec.ParseRecoveryStatement(req.Statement)
		if err != nil {
			return nil, &rpcError{code: connectCodeInvalidArgument, msg: err.Error()}
		}
		st, err := devicesec.ParseState(req.State)
		if err != nil {
			return nil, &rpcError{code: connectCodeInvalidArgument, msg: err.Error()}
		}
		cur := r.states[stmt.Account]
		if len(cur) == 0 {
			return nil, &rpcError{code: connectCodeFailedPrecondition, msg: "no states"}
		}
		head, _ := devicesec.ParseState(cur[len(cur)-1].State)
		pqKeys, _ := r.chainPQKeysLocked(stmt.Account)
		if err := devicesec.VerifyTransitionWithPQ(head, st, &stmt, &pqKeys); err != nil {
			return nil, &rpcError{code: connectCodePermissionDenied, msg: err.Error()}
		}
		rid := "rec-" + hex.EncodeToString(stmt.Nonce[:6])
		readyMs := r.nowMs + 2*dayMs
		r.recoveries[stmt.Account] = &fakeRecoveryRow{
			id:           rid,
			accountID:    stmt.Account,
			stmt:         stmt,
			target:       st,
			newRecEd:     slices.Clone(stmt.NewRecoveryEd[:]),
			newAuthMLKEM: slices.Clone(req.NewAuthorityMlkemPublicKey),
			readyMs:      readyMs,
		}
		return mustMarshal(&v1.SubmitRecoveryResponse{RecoveryId: rid, ReadyMs: uint64(max(0, readyMs))}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_COMPLETE_RECOVERY:
		var req v1.CompleteRecoveryRequest
		_ = proto.Unmarshal(reqBytes, &req)
		rid, sig := req.RecoveryId, req.Signature
		var rec *fakeRecoveryRow
		for _, row := range r.recoveries {
			if row.id == rid {
				rec = row
				break
			}
		}
		if rec == nil {
			return nil, &rpcError{code: connectCodeNotFound, msg: "no rec"}
		}
		label := append([]byte(recoveryDonePrefix), []byte(rec.id)...)
		if !ed25519.Verify(rec.stmt.NewMember.EdPublic[:], label, sig) {
			return nil, &rpcError{code: connectCodePermissionDenied, msg: "bad sig"}
		}
		if rec.rejected {
			return nil, &rpcError{code: connectCodeFailedPrecondition, msg: "vetoed"}
		}
		if !rec.completed {
			if r.nowMs < rec.readyMs {
				return nil, &rpcError{code: connectCodeFailedPrecondition, msg: "not ready"}
			}
			cur := r.states[rec.accountID]
			head, _ := devicesec.ParseState(cur[len(cur)-1].State)
			pqKeys, _ := r.chainPQKeysLocked(rec.accountID)
			if err := devicesec.VerifyTransitionWithPQ(head, rec.target, &rec.stmt, &pqKeys); err != nil {
				rec.rejected = true
				return nil, &rpcError{code: connectCodeFailedPrecondition, msg: err.Error()}
			}
			tb, _ := rec.target.MarshalBinary()
			sb, _ := rec.stmt.MarshalBinary()
			r.states[rec.accountID] = append(cur, &v1.SecurityState{State: tb, Recovery: sb})
			for _, rem := range rec.target.Core.Removed {
				if r.deviceAcct[rem] == rec.accountID {
					delete(r.devices, rem)
					delete(r.deviceMLKEM, rem)
					delete(r.deviceMLDSA, rem)
					r.removedDevices[rem] = true
				}
			}
			delete(r.removedDevices, rec.stmt.NewMember.ID)
			r.deviceAcct[rec.stmt.NewMember.ID] = rec.accountID
			r.devicePubs[rec.stmt.NewMember.ID] = slices.Clone(rec.stmt.NewMember.EdPublic[:])
			if len(rec.newAuthMLKEM) == devicesec.MLKEM768PublicKeySize {
				r.deviceMLKEM[rec.stmt.NewMember.ID] = slices.Clone(rec.newAuthMLKEM)
			}
			r.devices[rec.stmt.NewMember.ID] = &v1.Device{
				Id:   rec.stmt.NewMember.ID,
				Kind: v1.DeviceKind_DEVICE_KIND_CLIENT,
			}
			rec.completed = true
		}
		return mustMarshal(&v1.CompleteRecoveryResponse{
			DeviceId:         rec.stmt.NewAuthorityID,
			AccountPublicKey: r.accounts[rec.accountID],
		}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_GET_ACCOUNT_PREFS:
		_, acctID, aErr := r.auth(token)
		if aErr != nil {
			return nil, aErr
		}
		var req v1.GetAccountPrefsRequest
		_ = proto.Unmarshal(reqBytes, &req)
		return mustMarshal(&v1.GetAccountPrefsResponse{Object: r.prefs[acctID+":"+req.ObjectId]}), nil

	case corev1.RelayRpcMethod_RELAY_RPC_METHOD_PUT_ACCOUNT_PREFS:
		_, acctID, aErr := r.auth(token)
		if aErr != nil {
			return nil, aErr
		}
		var req v1.PutAccountPrefsRequest
		_ = proto.Unmarshal(reqBytes, &req)
		key := acctID + ":" + req.ObjectId
		cur := r.prefs[key]
		var curRev uint64
		if cur != nil {
			curRev = cur.Revision
		}
		if req.ExpectedRevision != curRev {
			return mustMarshal(&v1.PutAccountPrefsResponse{Applied: false}), nil
		}
		obj := &v1.AccountPrefsObject{
			ObjectId: req.ObjectId,
			Revision: curRev + 1,
			Envelope: req.Envelope,
		}
		r.prefs[key] = obj
		return mustMarshal(&v1.PutAccountPrefsResponse{Applied: true, Object: obj}), nil
	}

	return nil, &rpcError{code: connectCodeInvalidArgument, msg: "unhandled rpc"}
}

// relayVersionField is the protocol_version field number of each relay entry
// request (proto/remoteagent/v1/relay.proto); the fake rejects any other value
// so a test proves the engine sends the injected RelayVersion.
var relayVersionField = map[corev1.RelayRpcMethod]int32{
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_REGISTER_DEVICE: 7,
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_LOGIN:           4,
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_PEEK_PAIRING:    2,
	corev1.RelayRpcMethod_RELAY_RPC_METHOD_JOIN_PAIRING:    6,
}

func readVarintField(b []byte, field int32) uint64 {
	for len(b) > 0 {
		num, wtyp, n := protowire.ConsumeTag(b)
		if n < 0 {
			return 0
		}
		b = b[n:]
		if int32(num) == field && wtyp == protowire.VarintType {
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return 0
			}
			return v
		}
		m := protowire.ConsumeFieldValue(num, wtyp, b)
		if m < 0 {
			return 0
		}
		b = b[m:]
	}
	return 0
}

// oldRelayUnknownMethodError is what a relay built before PutDevicePQKeys
// existed answers: the generated Connect handler passes an unregistered path to
// http.NotFound, a plain-text 404, which the client maps to NotFound with no
// relay error details.
func oldRelayUnknownMethodError() *rpcError {
	rec := httptest.NewRecorder()
	http.NotFound(rec, httptest.NewRequest(http.MethodPost, "/remoteagent.v1.RelayService/PutDevicePQKeys", nil))
	res := rec.Result()
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	code, msg, details := ParseConnectErrorBody(int32(res.StatusCode), res.Header.Get("Content-Type"), body, "")
	return &rpcError{code: code, msg: msg, detail: ParseRelayErrorDetail(details)}
}
