package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExtractTextAndLicense(t *testing.T) {
	fields := extract(
		"姓名：张某\n手机号：13800000000\n近6个月机构查询次数：3次\n当前总负债：12.5万元",
		"企业名称：某某示例商贸有限公司\n统一社会信用代码：91350100M000100Y43",
	)
	if fields.Name != "张某" || fields.Phone != "13800000000" {
		t.Fatalf("unexpected identity extraction: %+v", fields)
	}
	if fields.InquiryCount == nil || *fields.InquiryCount != 3 {
		t.Fatalf("unexpected query count: %+v", fields.InquiryCount)
	}
	if fields.TotalDebtYuan == nil || *fields.TotalDebtYuan != 125000 {
		t.Fatalf("unexpected debt: %+v", fields.TotalDebtYuan)
	}
	if fields.CompanyName != "某某示例商贸有限公司" || fields.UnifiedCreditID != "91350100M000100Y43" {
		t.Fatalf("unexpected license extraction: %+v", fields)
	}
}

func TestMatchDoesNotOverstateEligibility(t *testing.T) {
	response, err := match(matchRequest{
		EmploymentType:   "employee",
		MonthlyNetIncome: 12000,
		MonthlyDebt:      3000,
		InquiryCount:     2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Products) != 1 || !response.Products[0].Matched {
		t.Fatalf("expected demo rule match: %+v", response.Products)
	}
	if !strings.Contains(response.Notice, "不代表真实") {
		t.Fatalf("missing non-guarantee notice: %q", response.Notice)
	}

	response, err = match(matchRequest{
		EmploymentType:   "business",
		MonthlyNetIncome: 20000,
		MonthlyDebt:      2000,
		InquiryCount:     1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if response.Products[0].Matched {
		t.Fatal("business match must require a recognizable license")
	}
}

func TestExtractHandlerRejectsOversizedInput(t *testing.T) {
	body := `{"reportText":"` + strings.Repeat("a", (1<<20)+1) + `"}`
	request := httptest.NewRequest(http.MethodPost, "/api/extract", strings.NewReader(body))
	recorder := httptest.NewRecorder()
	handleExtract(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadRequest)
	}

	var response map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("invalid error response: %v", err)
	}
	if response["error"] == "" {
		t.Fatal("expected an explicit error message")
	}
}
