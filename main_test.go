package main

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

const testHeader = "模型,时间,输入 Tokens,输出 Tokens,Cached Tokens,写缓存 Tokens(5min),写缓存 Tokens(1h)"

func TestDailyCost(t *testing.T) {
	input := strings.Join([]string{
		"\xef\xbb\xbf" + testHeader,
		"kimi-k3.1-pro,2026-11-27 23:58:38,1000,50,300,200,100",
		"kimi-k3.1-pro-highspeed,2026-11-27 23:59:59,500,20,100,50,0",
		"kimi-k3,2026-11-28 00:00:00,200,10,50,0,50",
	}, "\n")

	days, err := summarize(strings.NewReader(input))
	if err != nil {
		t.Fatalf("summarize() 返回错误：%v", err)
	}

	var output bytes.Buffer
	if err := writeCSV(&output, days); err != nil {
		t.Fatalf("writeCSV() 返回错误：%v", err)
	}

	expected := strings.Join([]string{
		"日期,请求数,普通输入 Tokens,输出 Tokens,Cached Tokens,写缓存 Tokens(5min),写缓存 Tokens(1h),总费用(元)",
		"2026-11-27,2,750,70,400,250,100,0.0274400",
		"2026-11-28,1,100,10,50,0,50,0.0051000",
		"合计,3,850,80,450,250,150,0.0325400",
		"",
	}, "\n")
	if output.String() != expected {
		t.Errorf("输出不符合预期：\n实际：\n%s\n预期：\n%s", output.String(), expected)
	}
}

func TestCobraRequiresInputAndOutput(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "缺少全部参数", wantErr: "required flag"},
		{name: "缺少 output", args: []string{"-i", "requests.csv"}, wantErr: "output"},
		{name: "缺少 input", args: []string{"-o", "daily.csv"}, wantErr: "input"},
		{name: "input 为空", args: []string{"--input=", "-o", "daily.csv"}, wantErr: "input 参数不能为空"},
		{name: "output 为空", args: []string{"-i", "requests.csv", "--output="}, wantErr: "output 参数不能为空"},
		{name: "拒绝位置参数", args: []string{"-i", "requests.csv", "-o", "daily.csv", "extra"}, wantErr: "unknown command"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			command := newRootCommand()
			command.SetArgs(test.args)
			command.SetOut(new(bytes.Buffer))
			command.SetErr(new(bytes.Buffer))

			err := command.Execute()
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("应返回包含 %q 的错误，实际错误：%v", test.wantErr, err)
			}
		})
	}
}

func TestCobraShortFlagsWriteOutput(t *testing.T) {
	directory := t.TempDir()
	inputPath := filepath.Join(directory, "requests.csv")
	outputPath := filepath.Join(directory, "daily.csv")
	input := testHeader + "\nkimi-k3.1-pro,2026-11-27 23:58:38,1000,50,300,200,100\n"
	if err := os.WriteFile(inputPath, []byte(input), 0o600); err != nil {
		t.Fatalf("写入测试输入：%v", err)
	}

	command := newRootCommand()
	command.SetArgs([]string{"-i", inputPath, "-o", outputPath})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() 返回错误：%v", err)
	}

	content, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("读取输出文件：%v", err)
	}
	expected := strings.Join([]string{
		"日期,请求数,普通输入 Tokens,输出 Tokens,Cached Tokens,写缓存 Tokens(5min),写缓存 Tokens(1h),总费用(元)",
		"2026-11-27,1,400,50,300,200,100,0.0141900",
		"合计,1,400,50,300,200,100,0.0141900",
		"",
	}, "\n")
	if string(content) != expected {
		t.Errorf("输出文件不符合预期：\n实际：\n%s\n预期：\n%s", content, expected)
	}
}

func TestCobraTimeRangeFilters(t *testing.T) {
	input := testHeader + "\n" + strings.Join([]string{
		"kimi-k3.1-pro,2026-11-27 23:59:59,0,0,0,0,0",
		"kimi-k3.1-pro,2026-11-28 00:00:00,0,0,0,0,0",
		"kimi-k3.1-pro,2026-11-28 12:00:00,0,0,0,0,0",
		"kimi-k3.1-pro,2026-11-28 23:59:59,0,0,0,0,0",
		"kimi-k3.1-pro,2026-11-29 00:00:00,0,0,0,0,0",
	}, "\n") + "\n"

	tests := []struct {
		name  string
		start string
		end   string
		want  string
	}{
		{
			name:  "只传 start",
			start: "2026-11-28 12:00:00",
			want: "2026-11-28,2,0,0,0,0,0,0.0000000\n" +
				"2026-11-29,1,0,0,0,0,0,0.0000000\n" +
				"合计,3,0,0,0,0,0,0.0000000\n",
		},
		{
			name: "只传 end",
			end:  "2026-11-28 12:00:00",
			want: "2026-11-27,1,0,0,0,0,0,0.0000000\n" +
				"2026-11-28,2,0,0,0,0,0,0.0000000\n" +
				"合计,3,0,0,0,0,0,0.0000000\n",
		},
		{
			name:  "同时传入并包含边界",
			start: "2026-11-28 00:00:00",
			end:   "2026-11-28 23:59:59",
			want: "2026-11-28,3,0,0,0,0,0,0.0000000\n" +
				"合计,3,0,0,0,0,0,0.0000000\n",
		},
		{
			name:  "start 和 end 相同",
			start: "2026-11-28 12:00:00",
			end:   "2026-11-28 12:00:00",
			want: "2026-11-28,1,0,0,0,0,0,0.0000000\n" +
				"合计,1,0,0,0,0,0,0.0000000\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			inputPath := filepath.Join(directory, "requests.csv")
			outputPath := filepath.Join(directory, "daily.csv")
			if err := os.WriteFile(inputPath, []byte(input), 0o600); err != nil {
				t.Fatalf("写入测试输入：%v", err)
			}

			args := []string{"-i", inputPath, "-o", outputPath}
			if test.start != "" {
				args = append(args, "--start", test.start)
			}
			if test.end != "" {
				args = append(args, "--end", test.end)
			}
			command := newRootCommand()
			command.SetArgs(args)
			if err := command.Execute(); err != nil {
				t.Fatalf("Execute() 返回错误：%v", err)
			}

			content, err := os.ReadFile(outputPath)
			if err != nil {
				t.Fatalf("读取输出文件：%v", err)
			}
			expected := "日期,请求数,普通输入 Tokens,输出 Tokens,Cached Tokens,写缓存 Tokens(5min),写缓存 Tokens(1h),总费用(元)\n" + test.want
			if string(content) != expected {
				t.Errorf("时间筛选输出不符合预期：\n实际：\n%s\n预期：\n%s", content, expected)
			}
		})
	}
}

func TestCobraRejectsInvalidTimeRange(t *testing.T) {
	tests := []struct {
		name    string
		start   string
		end     string
		wantErr string
	}{
		{name: "start 格式错误", start: "2026-11-28", wantErr: "start"},
		{name: "end 时间无效", end: "2026-11-28 25:00:00", wantErr: "end"},
		{name: "拒绝小数秒", start: "2026-11-28 00:00:00.1", wantErr: "格式必须为"},
		{
			name:    "start 晚于 end",
			start:   "2026-11-29 00:00:00",
			end:     "2026-11-28 23:59:59",
			wantErr: "start 不能晚于 end",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			inputPath := filepath.Join(directory, "requests.csv")
			outputPath := filepath.Join(directory, "daily.csv")
			if err := os.WriteFile(inputPath, []byte(testHeader), 0o600); err != nil {
				t.Fatalf("写入测试输入：%v", err)
			}

			args := []string{"-i", inputPath, "-o", outputPath}
			if test.start != "" {
				args = append(args, "--start", test.start)
			}
			if test.end != "" {
				args = append(args, "--end", test.end)
			}
			command := newRootCommand()
			command.SetArgs(args)
			err := command.Execute()
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("应返回包含 %q 的错误，实际错误：%v", test.wantErr, err)
			}
		})
	}
}

func TestParseTimeRangeUsesBeijingTime(t *testing.T) {
	filter, err := parseTimeRange("2026-11-28 00:00:00", "2026-11-28 23:59:59")
	if err != nil {
		t.Fatalf("parseTimeRange() 返回错误：%v", err)
	}
	if filter.start == nil || filter.end == nil {
		t.Fatal("start 和 end 均应被解析")
	}
	if got, want := filter.start.UTC().Format(timeLayout), "2026-11-27 16:00:00"; got != want {
		t.Errorf("start 对应的 UTC 时间：实际 %q，预期 %q", got, want)
	}
	if got, want := filter.end.UTC().Format(timeLayout), "2026-11-28 15:59:59"; got != want {
		t.Errorf("end 对应的 UTC 时间：实际 %q，预期 %q", got, want)
	}
}

func TestCobraDirectoryInputAggregatesAllParts(t *testing.T) {
	directory := t.TempDir()
	inputPath := filepath.Join(directory, "request-logs")
	if err := os.Mkdir(inputPath, 0o700); err != nil {
		t.Fatalf("创建测试输入目录：%v", err)
	}

	parts := []struct {
		name    string
		content string
	}{
		{
			name: "request_log_part_0001.csv",
			content: testHeader + "\n" +
				"kimi-k3.1-pro,2026-11-27 23:58:38,1000,50,300,200,100\n" +
				"kimi-k3,2026-11-28 00:00:00,200,10,50,0,50\n",
		},
		{
			name:    "request_log_part_0002.csv",
			content: testHeader + "\nkimi-k3.1-pro-highspeed,2026-11-27 23:59:59,500,20,100,50,0\n",
		},
	}
	for _, part := range parts {
		if err := os.WriteFile(filepath.Join(inputPath, part.name), []byte(part.content), 0o600); err != nil {
			t.Fatalf("写入测试 part 文件：%v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(inputPath, "unrelated.csv"), []byte("不应被读取"), 0o600); err != nil {
		t.Fatalf("写入非 part 文件：%v", err)
	}

	outputPath := filepath.Join(directory, "daily.csv")
	command := newRootCommand()
	command.SetArgs([]string{"--input", inputPath, "--output", outputPath})
	if err := command.Execute(); err != nil {
		t.Fatalf("Execute() 返回错误：%v", err)
	}

	content, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("读取输出文件：%v", err)
	}
	expected := strings.Join([]string{
		"日期,请求数,普通输入 Tokens,输出 Tokens,Cached Tokens,写缓存 Tokens(5min),写缓存 Tokens(1h),总费用(元)",
		"2026-11-27,2,750,70,400,250,100,0.0274400",
		"2026-11-28,1,100,10,50,0,50,0.0051000",
		"合计,3,850,80,450,250,150,0.0325400",
		"",
	}, "\n")
	if string(content) != expected {
		t.Errorf("目录汇总输出不符合预期：\n实际：\n%s\n预期：\n%s", content, expected)
	}
}

func TestRunRejectsDirectoryWithoutParts(t *testing.T) {
	inputPath := t.TempDir()
	outputPath := filepath.Join(t.TempDir(), "daily.csv")

	err := run(inputPath, outputPath)
	if err == nil || !strings.Contains(err.Error(), "未找到 request_log_part_*.csv") {
		t.Fatalf("应拒绝没有 part 文件的目录，实际错误：%v", err)
	}
}

func TestRunRejectsOutputOverwritingPart(t *testing.T) {
	inputPath := t.TempDir()
	partPath := filepath.Join(inputPath, "request_log_part_0001.csv")
	if err := os.WriteFile(partPath, []byte(testHeader), 0o600); err != nil {
		t.Fatalf("写入测试 part 文件：%v", err)
	}

	err := run(inputPath, partPath)
	if err == nil || !strings.Contains(err.Error(), "不能覆盖") {
		t.Fatalf("应拒绝覆盖输入 part 文件，实际错误：%v", err)
	}
}

func TestParseTokensEmptyAsZero(t *testing.T) {
	originalLogger := log.Logger
	var output bytes.Buffer
	log.Logger = zerolog.New(&output)
	t.Cleanup(func() { log.Logger = originalLogger })

	value, err := parseTokens([]string{"  "}, 0, "输出 Tokens", 12)
	if err != nil {
		t.Fatalf("空 Token 字段不应返回错误：%v", err)
	}
	if value != 0 {
		t.Errorf("空 Token 字段应返回 0，实际为 %d", value)
	}

	var entry struct {
		Level   string `json:"level"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(output.Bytes(), &entry); err != nil {
		t.Fatalf("解析 zerolog 输出：%v", err)
	}
	if entry.Level != "warn" {
		t.Errorf("日志级别应为 warn，实际为 %q", entry.Level)
	}
	expected := "第 12 行：输出 Tokens 为空，已按 0 处理"
	if entry.Message != expected {
		t.Errorf("警告消息不符合预期：实际 %q，预期 %q", entry.Message, expected)
	}
}

func TestRunRejectsSameInputAndOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "requests.csv")
	if err := os.WriteFile(path, []byte(testHeader), 0o600); err != nil {
		t.Fatalf("写入测试输入：%v", err)
	}

	err := run(path, path)
	if err == nil || !strings.Contains(err.Error(), "不能指向同一路径") {
		t.Fatalf("应拒绝相同的输入输出路径，实际错误：%v", err)
	}
}

func TestRejectCacheTokensExceedingInput(t *testing.T) {
	input := testHeader + "\nkimi-k3.1-pro,2026-11-27 00:00:00,100,0,60,50,0\n"
	_, err := summarize(strings.NewReader(input))
	if err == nil || !strings.Contains(err.Error(), "大于输入 Tokens") {
		t.Fatalf("应拒绝缓存 Tokens 大于输入 Tokens 的记录，实际错误：%v", err)
	}
}

func TestRejectUnknownModel(t *testing.T) {
	input := testHeader + "\nunknown-model,2026-11-27 00:00:00,100,0,0,0,0\n"
	_, err := summarize(strings.NewReader(input))
	if err == nil || !strings.Contains(err.Error(), "未知模型") {
		t.Fatalf("应拒绝未配置价格的模型，实际错误：%v", err)
	}
}
