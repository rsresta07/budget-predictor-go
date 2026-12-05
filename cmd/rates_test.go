package cmd

import (
	"math"
	"testing"
)

const nrbSample = `{"status":{"code":200},"data":{"payload":[
 {"date":"2026-11-29","rates":[{"currency":{"iso3":"USD","unit":1},"buy":"148.00","sell":"149.00"}]},
 {"date":"2026-12-01","rates":[
   {"currency":{"iso3":"INR","unit":100},"buy":"160.00","sell":"160.20"},
   {"currency":{"iso3":"USD","unit":1},"buy":"147.00","sell":"148.00"},
   {"currency":{"iso3":"JPY","unit":10},"buy":"9.30","sell":"9.40"},
   {"currency":{"iso3":"BAD","unit":0},"buy":"1","sell":"1"}]}
]}}`

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestParseNRBRates(t *testing.T) {
	r, err := parseNRBRates([]byte(nrbSample))
	if err != nil {
		t.Fatal(err)
	}
	if r.Date != "2026-12-01" || r.Source != "Nepal Rastra Bank" {
		t.Fatalf("newest entry must win: %+v", r)
	}
	if !near(r.Rates["USD"], 147.5) || !near(r.Rates["INR"], 1.601) || !near(r.Rates["JPY"], 0.935) {
		t.Fatalf("rates = %v", r.Rates)
	}
	if _, ok := r.Rates["BAD"]; ok {
		t.Fatal("a zero unit must be skipped")
	}
	if _, err := parseNRBRates([]byte(`{"data":{"payload":null}}`)); err == nil {
		t.Fatal("empty payload must be an error")
	}
	if _, err := parseNRBRates([]byte(`not json`)); err == nil {
		t.Fatal("garbage must be an error")
	}
}

func TestParseERAPIRates(t *testing.T) {
	r, err := parseERAPIRates([]byte(`{"result":"success","base_code":"NPR","rates":{"NPR":1,"USD":0.008,"INR":0.625}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !near(r.Rates["USD"], 125) || !near(r.Rates["INR"], 1.6) {
		t.Fatalf("rates = %v", r.Rates)
	}
	if _, ok := r.Rates["NPR"]; ok {
		t.Fatal("base currency is implicit")
	}
	if _, err := parseERAPIRates([]byte(`{"result":"error"}`)); err == nil {
		t.Fatal("failure result must be an error")
	}
}

func TestToNPR(t *testing.T) {
	rates := map[string]float64{"USD": 148}
	if v, ok := toNPR(10, "usd", rates); !ok || v != 1480 {
		t.Fatalf("usd = %v %v", v, ok)
	}
	if v, ok := toNPR(10, "", rates); !ok || v != 10 {
		t.Fatalf("blank must mean NPR, got %v %v", v, ok)
	}
	if _, ok := toNPR(10, "EUR", rates); ok {
		t.Fatal("unknown currency must not convert")
	}
	if normaliseCurrency(" usd ") != "USD" || normaliseCurrency("") != "NPR" {
		t.Fatal("normaliseCurrency")
	}
}
