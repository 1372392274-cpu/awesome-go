package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed index.html
var page []byte

var (
	namePattern     = regexp.MustCompile(`(?:客户)?姓名\s*[:：]?\s*([\p{Han}·]{2,12})`)
	phonePattern    = regexp.MustCompile(`(?:手机号码|手机号|联系电话|电话)\s*[:：]?\s*((?:\+?86[- ]?)?1[3-9]\d{9})`)
	queryPattern    = regexp.MustCompile(`(?:近\s*(?:6|12)个月\s*)?(?:贷款|信用卡)?(?:机构)?查询(?:次数)?\s*[:：]?\s*(\d{1,2})\s*次?`)
	debtPattern     = regexp.MustCompile(`(?:当前)?(?:总)?负债(?:余额)?\s*[:：]?\s*([\d,.]+)\s*(万元|万|元)?`)
	companyPattern  = regexp.MustCompile(`(?:企业名称|公司名称|名称)\s*[:：]\s*([^\r\n]{2,80})`)
	creditCodeRegex = regexp.MustCompile(`统一社会信用代码\s*[:：]\s*([0-9A-HJ-NPQRTUWXY]{18})`)
)

type extractRequest struct {
	ReportText  string `json:"reportText"`
	LicenseText string `json:"licenseText"`
}

type extractedFields struct {
	Name            string   `json:"name,omitempty"`
	Phone           string   `json:"phone,omitempty"`
	InquiryCount    *int     `json:"inquiryCount,omitempty"`
	TotalDebtYuan   *float64 `json:"totalDebtYuan,omitempty"`
	CompanyName     string   `json:"companyName,omitempty"`
	UnifiedCreditID string   `json:"unifiedCreditId,omitempty"`
	Notes           []string `json:"notes"`
}

type matchRequest struct {
	EmploymentType   string  `json:"employmentType"`
	MonthlyNetIncome float64 `json:"monthlyNetIncome"`
	MonthlyDebt      float64 `json:"monthlyDebt"`
	InquiryCount     int     `json:"inquiryCount"`
	LicenseText      string  `json:"licenseText"`
}

type productResult struct {
	Name    string   `json:"name"`
	Matched bool     `json:"matched"`
	Reasons []string `json:"reasons"`
}

type matchResponse struct {
	Products []productResult `json:"products"`
	Advice   []string        `json:"advice"`
	Notice   string          `json:"notice"`
}

const notice = "仅为演示规则结果，不代表真实金融机构产品、授信资格或审批承诺。申请前请向持牌机构核实最新政策、费用和适用条件。"

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(page)
	})
	mux.HandleFunc("POST /api/extract", handleExtract)
	mux.HandleFunc("POST /api/match", handleMatch)

	listener, err := net.Listen("tcp", "127.0.0.1:8080")
	if err != nil {
		panic(fmt.Errorf("listen on 127.0.0.1:8080: %w", err))
	}
	server := &http.Server{
		Handler:           securityHeaders(mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	fmt.Println("贷款匹配演示已启动：http://127.0.0.1:8080")
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		panic(fmt.Errorf("serve demo: %w", err))
	}
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func handleExtract(w http.ResponseWriter, r *http.Request) {
	var request extractRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, extract(request.ReportText, request.LicenseText))
}

func handleMatch(w http.ResponseWriter, r *http.Request) {
	var request matchRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	response, err := match(request)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("请求内容无效：%w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("请求只能包含一个 JSON 对象")
	}
	return nil
}

func extract(reportText, licenseText string) extractedFields {
	fields := extractedFields{Notes: []string{
		"提取依赖文本中的标签格式，可能遗漏或误读；请逐项核对原件后再用于判断。",
		"本演示不做 PDF、图片 OCR，不保存或上传输入内容。",
	}}
	if match := namePattern.FindStringSubmatch(reportText); len(match) == 2 {
		fields.Name = match[1]
	}
	if match := phonePattern.FindStringSubmatch(reportText); len(match) == 2 {
		fields.Phone = strings.TrimSpace(match[1])
	}
	if match := queryPattern.FindStringSubmatch(reportText); len(match) == 2 {
		if value, err := strconv.Atoi(match[1]); err == nil {
			fields.InquiryCount = &value
		}
	}
	if match := debtPattern.FindStringSubmatch(reportText); len(match) == 3 {
		if value, ok := parseAmount(match[1], match[2]); ok {
			fields.TotalDebtYuan = &value
		}
	}
	if match := companyPattern.FindStringSubmatch(licenseText); len(match) == 2 {
		fields.CompanyName = strings.TrimSpace(match[1])
	}
	if match := creditCodeRegex.FindStringSubmatch(strings.ToUpper(licenseText)); len(match) == 2 {
		fields.UnifiedCreditID = match[1]
	}
	return fields
}

func parseAmount(raw, unit string) (float64, bool) {
	value, err := strconv.ParseFloat(strings.ReplaceAll(raw, ",", ""), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	if unit == "万" || unit == "万元" {
		value *= 10000
	}
	return value, true
}

func match(request matchRequest) (matchResponse, error) {
	if request.EmploymentType != "employee" && request.EmploymentType != "business" {
		return matchResponse{}, errors.New("请选择上班族或经营者")
	}
	if !validNonNegative(request.MonthlyNetIncome) || !validNonNegative(request.MonthlyDebt) {
		return matchResponse{}, errors.New("收入和月供负债须为有效的非负金额")
	}
	if request.InquiryCount < 0 || request.InquiryCount > 10000 {
		return matchResponse{}, errors.New("查询次数须为 0 到 10000 之间的整数")
	}

	products := []productResult{}
	switch request.EmploymentType {
	case "employee":
		products = append(products, assess("演示·工薪信用贷", request, 8000, 0.60, false))
	case "business":
		products = append(products, assess("演示·经营周转贷", request, 10000, 0.65, true))
	}
	response := matchResponse{
		Products: products,
		Advice: []string{
			"先核对征信报告中的负债、月供和查询明细；总负债余额不等于每月还款额。",
			"若近期机构查询较多，先避免短期内重复提交申请，并核实是否存在可先结清或纠正的记录。",
			"不要向个人账户支付“包装费”“保证过审费”；核验机构资质、综合年化成本和合同条款。",
		},
		Notice: notice,
	}
	if !products[0].Matched {
		response.Advice = append([]string{"当前未满足这条演示规则；这不等于真实机构拒贷，可补充核实资料并咨询持牌机构。"}, response.Advice...)
	}
	return response, nil
}

func assess(name string, request matchRequest, minimumIncome, maxDebtRatio float64, requiresLicense bool) productResult {
	result := productResult{Name: name, Matched: true}
	if request.MonthlyNetIncome < minimumIncome {
		result.Matched = false
		result.Reasons = append(result.Reasons, fmt.Sprintf("演示规则要求月净收入不低于 %.0f 元", minimumIncome))
	}
	if request.MonthlyNetIncome == 0 || request.MonthlyDebt/request.MonthlyNetIncome > maxDebtRatio {
		result.Matched = false
		result.Reasons = append(result.Reasons, fmt.Sprintf("演示规则要求月供负债/月净收入不高于 %.0f%%", maxDebtRatio*100))
	}
	if request.InquiryCount > 6 {
		result.Matched = false
		result.Reasons = append(result.Reasons, "演示规则要求近 6/12 个月查询次数不超过 6 次")
	}
	if requiresLicense {
		fields := extract("", request.LicenseText)
		if fields.CompanyName == "" || fields.UnifiedCreditID == "" {
			result.Matched = false
			result.Reasons = append(result.Reasons, "演示规则要求能从营业执照文本识别企业名称和统一社会信用代码")
		}
	}
	if result.Matched {
		result.Reasons = []string{"满足本演示的收入、月供负债比例及查询次数规则；不代表真实授信结论。"}
	}
	return result
}

func validNonNegative(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
