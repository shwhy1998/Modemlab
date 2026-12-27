package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"modemlab/internal/apply"
	"modemlab/internal/collector"
	"modemlab/internal/config"
	"modemlab/internal/model"
)

func TestPONStatusAndAction(t *testing.T) {
	col := collector.New(true, "test")
	st := config.NewStore(true)
	rb := apply.NewManager(true, false)
	srv := New(col, st, rb, true, false)
	srv.SetAuth(AuthConfig{Enabled: false})
	h := srv.Handler()

	// GET /api/v1/pon/status
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/pon/status", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/pon/status status = %d, want 200", rec.Code)
	}
	var detail model.PONDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.Factory.Model == "" || detail.Optical.Chip == "" || len(detail.Flows) == 0 {
		t.Fatalf("expected populated mock PONDetail, got %+v", detail)
	}

	// POST /api/v1/pon/action valid
	for _, act := range []string{"register", "calibrate", "reinit"} {
		rec = httptest.NewRecorder()
		body := bytes.NewBufferString(`{"action":"` + act + `"}`)
		req = httptest.NewRequest(http.MethodPost, "/api/v1/pon/action", body)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/v1/pon/action (%s) = %d, want 200", act, rec.Code)
		}
	}

	// POST /api/v1/pon/action invalid
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/pon/action", bytes.NewBufferString(`{"action":"stop"}`))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid action status = %d, want 400", rec.Code)
	}

	// Readonly rejects action
	srvRO := New(col, st, rb, true, true)
	srvRO.SetAuth(AuthConfig{Enabled: false})
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/pon/action", bytes.NewBufferString(`{"action":"register"}`))
	srvRO.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("readonly action status = %d, want 403", rec.Code)
	}
}

func TestPlanPONExtendedValidation(t *testing.T) {
	st := config.NewStore(true)
	// Valid extended EPON config
	steps, err := st.PlanPON(model.PONConfig{
		Mode:             "10gepon_asym",
		OperatorID:       "CTC",
		OAMOperator:      "ctc",
		EPONAuthMode:     "mac",
		CTCOUI:           "111111",
		ONUModel:         "769E",
		VendorID:         "ZTEG",
		EquipmentID:      "ZXHN F7005TV3",
		HardwareVersion:  "V1.1",
		SoftwareVersionA: "V6.0.10P1N1",
		DDMRxOffset:      "-1.25",
		DDMTxOffset:      "0.5",
	})
	if err != nil {
		t.Fatalf("valid extended EPON config rejected: %v", err)
	}
	if len(steps) < 10 {
		t.Fatalf("expected extended steps, got %v", steps)
	}

	// Invalid cases
	bad := []model.PONConfig{
		{Mode: "10gepon_asym", OperatorID: "CTC", OAMOperator: "ctc", EPONAuthMode: "bad"},
		{Mode: "10gepon_asym", OperatorID: "CTC", OAMOperator: "ctc", CTCOUI: "12345"},
		{Mode: "10gepon_asym", OperatorID: "CTC", OAMOperator: "ctc", VendorID: "ZT"},
		{Mode: "10gepon_asym", OperatorID: "CTC", OAMOperator: "ctc", DDMRxOffset: "25"},
		{Mode: "xgpon", OperatorID: "CTC", OAMOperator: "ctc", OMCCVersion: "0x99"},
	}
	for i, cfg := range bad {
		if _, err := st.PlanPON(cfg); err == nil {
			t.Fatalf("case %d expected validation error, got nil", i)
		}
	}
}
