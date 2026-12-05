package web

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	vraxterv1 "github.com/vraxter/core/pkg/api/v1"
	"github.com/vraxter/core/pkg/kernel"
	"github.com/vraxter/core/pkg/runtime"
)

func (b *BFF) handleListObjectives(w http.ResponseWriter, r *http.Request, _ *webSession) {
	limit := 50
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 && l <= 200 {
		limit = l
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.objCli.ListObjectives(ctx, &vraxterv1.ListObjectivesRequest{
		TenantId:   b.cfg.TenantID,
		VerticalId: b.cfg.VerticalID,
		Status:     strings.TrimSpace(r.URL.Query().Get("status")),
		Limit:      int32(limit),
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleGetObjective(w http.ResponseWriter, r *http.Request, _ *webSession) {
	id := strings.TrimSpace(r.URL.Query().Get("objective_id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "objective_id query param is required")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.objCli.GetObjective(ctx, &vraxterv1.GetObjectiveRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, ObjectiveId: id,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, http.StatusOK, resp.GetResultJson())
}

func (b *BFF) handleCreateObjective(w http.ResponseWriter, r *http.Request, _ *webSession) {
	var raw json.RawMessage
	if err := decodeLimitedJSON(r, &raw); err != nil || len(raw) == 0 {
		writeJSONError(w, http.StatusBadRequest, "valid Objective spec JSON is required")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.objCli.CreateObjective(ctx, &vraxterv1.CreateObjectiveRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, SpecJson: raw,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, http.StatusOK, resp.GetResultJson())
}

func (b *BFF) handleResumeObjective(w http.ResponseWriter, r *http.Request, _ *webSession) {
	var req struct {
		ObjectiveID string `json:"objective_id"`
	}
	if err := decodeLimitedJSON(r, &req); err != nil || strings.TrimSpace(req.ObjectiveID) == "" {
		writeJSONError(w, http.StatusBadRequest, "objective_id is required")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.objCli.ResumeObjective(ctx, &vraxterv1.ResumeObjectiveRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, ObjectiveId: strings.TrimSpace(req.ObjectiveID),
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, http.StatusOK, resp.GetResultJson())
}

func (b *BFF) handleAbortObjective(w http.ResponseWriter, r *http.Request, _ *webSession) {
	var req struct {
		ObjectiveID string `json:"objective_id"`
		Reason      string `json:"reason"`
	}
	if err := decodeLimitedJSON(r, &req); err != nil || strings.TrimSpace(req.ObjectiveID) == "" {
		writeJSONError(w, http.StatusBadRequest, "objective_id is required")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.objCli.AbortObjective(ctx, &vraxterv1.AbortObjectiveRequest{
		TenantId:    b.cfg.TenantID,
		VerticalId:  b.cfg.VerticalID,
		ObjectiveId: strings.TrimSpace(req.ObjectiveID),
		Reason:      strings.TrimSpace(req.Reason),
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, http.StatusOK, resp.GetResultJson())
}

func (b *BFF) handleListApprovals(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.approvCli.ListPending(ctx, &vraxterv1.ListPendingRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleResolveApproval(w http.ResponseWriter, r *http.Request, _ *webSession) {
	var req struct {
		ApprovalID         string          `json:"approval_id"`
		Nonce              string          `json:"nonce"`
		Decision           string          `json:"decision"`
		Reason             string          `json:"reason"`
		SignedApprovalJSON json.RawMessage `json:"signed_approval,omitempty"`
	}
	if err := decodeLimitedJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.approvCli.ResolveApproval(ctx, &vraxterv1.ResolveApprovalRequest{
		TenantId:           b.cfg.TenantID,
		VerticalId:         b.cfg.VerticalID,
		ApprovalId:         req.ApprovalID,
		Nonce:              req.Nonce,
		Decision:           req.Decision,
		Reason:             req.Reason,
		SignedApprovalJson: req.SignedApprovalJSON,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleListCapabilities(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.objCli.ListCapabilities(ctx, &vraxterv1.ListCapabilitiesRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, http.StatusOK, resp.GetCapabilitiesJson())
}

func (b *BFF) handleListSkills(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.skillCli.ListSkills(ctx, &vraxterv1.ListSkillsRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleInspectSkill(w http.ResponseWriter, r *http.Request, _ *webSession) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "name query param is required")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.skillCli.InspectSkill(ctx, &vraxterv1.InspectSkillRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, Name: name,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleExecuteSkill(w http.ResponseWriter, r *http.Request, _ *webSession) {
	var req struct {
		SkillName      string          `json:"skill_name"`
		Input          json.RawMessage `json:"input"`
		SecretRefs     []string        `json:"secret_refs,omitempty"`
		IdempotencyKey string          `json:"idempotency_key,omitempty"`
	}
	if err := decodeLimitedJSON(r, &req); err != nil || strings.TrimSpace(req.SkillName) == "" {
		writeJSONError(w, http.StatusBadRequest, "skill_name is required")
		return
	}
	payload := req.Input
	if len(payload) == 0 {
		payload = []byte("{}")
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.skillCli.ExecuteSkill(ctx, &vraxterv1.ExecuteSkillRequest{
		TenantId:       b.cfg.TenantID,
		VerticalId:     b.cfg.VerticalID,
		SkillName:      strings.TrimSpace(req.SkillName),
		InputJson:      payload,
		SecretRefs:     req.SecretRefs,
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, http.StatusOK, resp.GetResultJson())
}

func (b *BFF) handleListSessions(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.sessionCli.ListSessions(ctx, &vraxterv1.ListSessionsRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleGetSession(w http.ResponseWriter, r *http.Request, _ *webSession) {
	id := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "session_id query param is required")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.sessionCli.GetSession(ctx, &vraxterv1.GetSessionRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, SessionId: id, LastTurns: 100,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleCreateSession(w http.ResponseWriter, r *http.Request, _ *webSession) {
	var req struct {
		Title string `json:"title"`
	}
	if err := decodeLimitedJSON(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "Operations Console Session"
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.sessionCli.CreateSession(ctx, &vraxterv1.CreateSessionRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, Title: title, MaxTurns: 100, TtlNs: int64(86400_000_000_000),
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleConverse(w http.ResponseWriter, r *http.Request, _ *webSession) {
	var req struct {
		SessionID string `json:"session_id"`
		Message   string `json:"message"`
		PlanMode  string `json:"plan_mode"`
	}
	if err := decodeLimitedJSON(r, &req); err != nil || strings.TrimSpace(req.Message) == "" {
		writeJSONError(w, http.StatusBadRequest, "message is required")
		return
	}
	mode := strings.TrimSpace(req.PlanMode)
	if mode == "" {
		mode = "auto"
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.sessionCli.Converse(ctx, &vraxterv1.ConverseRequest{
		TenantId:   b.cfg.TenantID,
		VerticalId: b.cfg.VerticalID,
		SessionId:  strings.TrimSpace(req.SessionID),
		Message:    strings.TrimSpace(req.Message),
		PlanMode:   mode,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleResolvePlan(w http.ResponseWriter, r *http.Request, _ *webSession) {
	var req struct {
		SessionID string `json:"session_id"`
		PlanID    string `json:"plan_id"`
		Approved  bool   `json:"approved"`
	}
	if err := decodeLimitedJSON(r, &req); err != nil || strings.TrimSpace(req.PlanID) == "" {
		writeJSONError(w, http.StatusBadRequest, "plan_id is required")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	stream, err := b.sessionCli.ResolvePlan(ctx, &vraxterv1.ResolvePlanRequest{
		TenantId:   b.cfg.TenantID,
		VerticalId: b.cfg.VerticalID,
		SessionId:  strings.TrimSpace(req.SessionID),
		PlanId:     strings.TrimSpace(req.PlanID),
		Approved:   req.Approved,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	var finalResp *vraxterv1.ConverseResponse
	for {
		ev, sErr := stream.Recv()
		if sErr == io.EOF {
			break
		}
		if sErr != nil {
			writeJSONError(w, http.StatusBadGateway, sErr.Error())
			return
		}
		if ev.GetFinalResponse() != nil {
			finalResp = ev.GetFinalResponse()
		}
	}
	if finalResp == nil {
		writeJSON(w, http.StatusOK, map[string]any{"resolved": true, "approved": req.Approved})
		return
	}
	writeProtoOrErr(w, finalResp, nil)
}

func (b *BFF) handleSearchPlaybooks(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.playbookCli.SearchPlaybooks(ctx, &vraxterv1.SearchPlaybooksRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, Query: r.URL.Query().Get("q"), Limit: 25,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleHealth(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.configCli.GetHealth(ctx, &vraxterv1.GetHealthRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleGetConfig(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.configCli.GetConfig(ctx, &vraxterv1.GetConfigRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, http.StatusOK, resp.GetConfigJson())
}

func (b *BFF) handleBlastRadius(w http.ResponseWriter, r *http.Request, _ *webSession) {
	root := strings.TrimSpace(r.URL.Query().Get("root"))
	if root == "" {
		writeJSONError(w, http.StatusBadRequest, "root query param is required")
		return
	}
	depth := 3
	if d, err := strconv.Atoi(r.URL.Query().Get("depth")); err == nil && d > 0 && d <= 8 {
		depth = d
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.topoCli.QueryBlastRadius(ctx, &vraxterv1.QueryBlastRadiusRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, RootNodeId: root, MaxDepth: int32(depth),
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleAuditVerify(w http.ResponseWriter, r *http.Request, _ *webSession) {
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.auditCli.VerifyChain(ctx, &vraxterv1.VerifyChainRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleAuditQuery(w http.ResponseWriter, r *http.Request, _ *webSession) {
	limit := 50
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 && l <= 200 {
		limit = l
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.auditCli.QueryAudit(ctx, &vraxterv1.QueryAuditRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
		Kind: r.URL.Query().Get("kind"), Limit: int32(limit),
	})
	writeProtoOrErr(w, resp, err)
}

func (b *BFF) handleExportEvidence(w http.ResponseWriter, r *http.Request, _ *webSession) {
	objID := strings.TrimSpace(r.URL.Query().Get("objective_id"))
	if objID == "" {
		writeJSONError(w, http.StatusBadRequest, "objective_id query param is required")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	resp, err := b.objCli.ExportEvidence(ctx, &vraxterv1.ExportEvidenceRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, ObjectiveId: objID,
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeRawJSON(w, http.StatusOK, resp.GetBundleJson())
}

func (b *BFF) handleVerifyEvidence(w http.ResponseWriter, r *http.Request, _ *webSession) {
	var req struct {
		ObjectiveID     string `json:"objective_id"`
		TrustedPubKey   string `json:"trusted_pub_key,omitempty"`
	}
	if err := decodeLimitedJSON(r, &req); err != nil || strings.TrimSpace(req.ObjectiveID) == "" {
		writeJSONError(w, http.StatusBadRequest, "objective_id is required")
		return
	}
	ctx, cancel := b.rpcCtx(r)
	defer cancel()
	expResp, err := b.objCli.ExportEvidence(ctx, &vraxterv1.ExportEvidenceRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID, ObjectiveId: strings.TrimSpace(req.ObjectiveID),
	})
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	var bundle kernel.EvidenceBundle
	if err := json.Unmarshal(expResp.GetBundleJson(), &bundle); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "invalid evidence bundle JSON")
		return
	}

	pubHex := strings.TrimSpace(req.TrustedPubKey)
	if pubHex == "" {
		pubHex = strings.TrimSpace(bundle.SignerPubKey)
	}
	pubBytes, hexErr := hex.DecodeString(pubHex)
	var verifyErr error
	if hexErr != nil || len(pubBytes) != ed25519.PublicKeySize {
		verifyErr = hexErr
		if verifyErr == nil {
			verifyErr = io.ErrUnexpectedEOF
		}
	} else {
		verifyErr = runtime.VerifyEvidenceBundle(bundle, []ed25519.PublicKey{ed25519.PublicKey(pubBytes)})
	}

	chainResp, chainErr := b.auditCli.VerifyChain(ctx, &vraxterv1.VerifyChainRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
	})
	chainValid := chainErr == nil && chainResp.GetValid() && chainResp.GetDualSinkConsistent()
	verdict := map[string]any{
		"bundle_id":        bundle.BundleID,
		"objective_id":     bundle.ObjectiveID,
		"signature_valid":  verifyErr == nil,
		"chain_valid":      chainValid,
		"assurance_level":  bundle.AssuranceLevel,
		"assurance_note":   bundle.AssuranceNote,
		"signer_pub_key":   bundle.SignerPubKey,
		"audit_seq_range":  []uint64{bundle.AuditSeqFrom, bundle.AuditSeqTo},
		"audit_head_hash":  bundle.AuditHeadHash,
		"verified_at":      b.now().UTC().Format("2006-01-02T15:04:05Z07:00"),
	}
	if verifyErr != nil {
		verdict["error"] = verifyErr.Error()
	}
	writeJSON(w, http.StatusOK, verdict)
}
