package main

import (
	"bufio"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/spf13/cobra"

	"github.com/rs/zerolog/log"
)

const timeLayout = "2006-01-02 15:04:05"

var (
	tokensPerMillion = decimal.NewFromInt(1_000_000)
	beijingLocation  = time.FixedZone("Asia/Shanghai", 8*60*60)
)

// modelPrice 官方刊例价，单位为“元/百万 Tokens”。
type modelPrice struct {
	input   decimal.Decimal
	output  decimal.Decimal
	cached  decimal.Decimal
	write5m decimal.Decimal
	write1h decimal.Decimal
}

var modelPrices = map[string]modelPrice{
	"kimi-k3.1-pro": {
		input:   decimal.RequireFromString("13"),
		output:  decimal.RequireFromString("68"),
		cached:  decimal.RequireFromString("1.3"),
		write5m: decimal.RequireFromString("13"),
		write1h: decimal.RequireFromString("26"),
	},
	"kimi-k3.1-pro-highspeed": {
		input:   decimal.RequireFromString("26"),
		output:  decimal.RequireFromString("136"),
		cached:  decimal.RequireFromString("1.3"),
		write5m: decimal.RequireFromString("26"),
		write1h: decimal.RequireFromString("52"),
	},
	"kimi-k3": {
		input:   decimal.RequireFromString("20"),
		output:  decimal.RequireFromString("100"),
		cached:  decimal.RequireFromString("2"),
		write5m: decimal.RequireFromString("20"),
		write1h: decimal.RequireFromString("40"),
	},
}

type tokenUsage struct {
	regularInput uint64
	output       uint64
	cached       uint64
	write5m      uint64
	write1h      uint64
}

type dayStat struct {
	requests uint64
	tokens   tokenUsage
	cost     decimal.Decimal
}

type timeRange struct {
	start *time.Time
	end   *time.Time
}

func (r timeRange) contains(value time.Time) bool {
	if r.start != nil && value.Before(*r.start) {
		return false
	}
	if r.end != nil && value.After(*r.end) {
		return false
	}
	return true
}

func parseTimeRange(startValue, endValue string) (timeRange, error) {
	var result timeRange
	if startValue != "" {
		parsed, err := parseBeijingTime("start", startValue)
		if err != nil {
			return result, err
		}
		result.start = &parsed
	}
	if endValue != "" {
		parsed, err := parseBeijingTime("end", endValue)
		if err != nil {
			return result, err
		}
		result.end = &parsed
	}
	if result.start != nil && result.end != nil && result.start.After(*result.end) {
		return result, errors.New("start 不能晚于 end")
	}
	return result, nil
}

func parseBeijingTime(name, value string) (time.Time, error) {
	parsed, err := time.ParseInLocation(timeLayout, value, beijingLocation)
	if err != nil {
		return time.Time{}, fmt.Errorf("解析 %s 参数 %q（北京时间）：%w", name, value, err)
	}
	// time.ParseInLocation 会接受布局中未声明的小数秒，因此回格式化以确保格式完全一致。
	if parsed.Format(timeLayout) != value {
		return time.Time{}, fmt.Errorf("%s 参数 %q 的格式必须为 %s", name, value, timeLayout)
	}
	return parsed, nil
}

func (s *dayStat) add(usage tokenUsage, requests uint64, cost decimal.Decimal) {
	s.requests += requests
	s.tokens.regularInput += usage.regularInput
	s.tokens.output += usage.output
	s.tokens.cached += usage.cached
	s.tokens.write5m += usage.write5m
	s.tokens.write1h += usage.write1h
	s.cost = s.cost.Add(cost)
}

func (p modelPrice) cost(usage tokenUsage) decimal.Decimal {
	total := decimal.NewFromUint64(usage.regularInput).Mul(p.input)
	total = total.Add(decimal.NewFromUint64(usage.output).Mul(p.output))
	total = total.Add(decimal.NewFromUint64(usage.cached).Mul(p.cached))
	total = total.Add(decimal.NewFromUint64(usage.write5m).Mul(p.write5m))
	total = total.Add(decimal.NewFromUint64(usage.write1h).Mul(p.write1h))
	return total.Div(tokensPerMillion)
}

type columnSet struct {
	model   int
	time    int
	input   int
	output  int
	cached  int
	write5m int
	write1h int
}

func main() {
	if err := newRootCommand().Execute(); err != nil {
		log.Error().Err(err).Msg("错误")
		os.Exit(1)
	}
}

func newRootCommand() *cobra.Command {
	var inputPath, outputPath, start, end string

	command := &cobra.Command{
		Use:   "kimi-daily-cost",
		Short: "按日统计 Moonshot 开放平台请求日志的刊例费用",
		Example: "  kimi-daily-cost -i requests.csv -o daily-cost.csv\n" +
			"  kimi-daily-cost -i request-logs/ -o daily-cost.csv\n" +
			"  kimi-daily-cost -i requests.csv -o daily-cost.csv --start \"2026-11-01 00:00:00\" --end \"2026-11-30 23:59:59\"",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(_ *cobra.Command, _ []string) error {
			if strings.TrimSpace(inputPath) == "" {
				return errors.New("input 参数不能为空")
			}
			if strings.TrimSpace(outputPath) == "" {
				return errors.New("output 参数不能为空")
			}
			return runWithTimeRange(inputPath, outputPath, start, end)
		},
	}

	flags := command.Flags()
	flags.StringVarP(&inputPath, "input", "i", "", "请求日志 CSV 文件或包含 request_log_part_*.csv 的目录（必填）")
	flags.StringVarP(&outputPath, "output", "o", "", "按日统计结果 CSV 输出路径（必填）")
	flags.StringVar(&start, "start", "", "筛选起始时间（北京时间，格式 2006-01-02 15:04:05，包含该时间点）")
	flags.StringVar(&end, "end", "", "筛选结束时间（北京时间，格式 2006-01-02 15:04:05，包含该时间点）")
	if err := command.MarkFlagRequired("input"); err != nil {
		panic(fmt.Sprintf("标记 input 为必填参数：%v", err))
	}
	if err := command.MarkFlagRequired("output"); err != nil {
		panic(fmt.Sprintf("标记 output 为必填参数：%v", err))
	}
	return command
}

func run(inputPath, outputPath string) error {
	return runWithTimeRange(inputPath, outputPath, "", "")
}

func runWithTimeRange(inputPath, outputPath, start, end string) error {
	filter, err := parseTimeRange(start, end)
	if err != nil {
		return err
	}

	inputAbsolute, err := filepath.Abs(inputPath)
	if err != nil {
		return fmt.Errorf("解析输入路径：%w", err)
	}
	outputAbsolute, err := filepath.Abs(outputPath)
	if err != nil {
		return fmt.Errorf("解析输出文件路径：%w", err)
	}
	if inputAbsolute == outputAbsolute {
		return errors.New("input 和 output 不能指向同一路径")
	}

	inputPaths, err := resolveInputPaths(inputAbsolute)
	if err != nil {
		return err
	}

	stats := make(map[string]*dayStat)
	for _, path := range inputPaths {
		if path == outputAbsolute {
			return errors.New("output 不能覆盖输入目录中的 part 文件")
		}
		fileStats, err := summarizeFile(path, filter)
		if err != nil {
			return err
		}
		for date, fileStat := range fileStats {
			stat := stats[date]
			if stat == nil {
				stats[date] = fileStat
				continue
			}
			stat.add(fileStat.tokens, fileStat.requests, fileStat.cost)
		}
	}

	output, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("创建输出文件：%w", err)
	}
	if err := writeCSV(output, stats); err != nil {
		_ = output.Close()
		return err
	}
	if err := output.Close(); err != nil {
		return fmt.Errorf("关闭输出文件：%w", err)
	}
	return nil
}

func resolveInputPaths(inputPath string) ([]string, error) {
	info, err := os.Stat(inputPath)
	if err != nil {
		return nil, fmt.Errorf("获取输入路径信息：%w", err)
	}
	if !info.IsDir() {
		return []string{inputPath}, nil
	}

	entries, err := os.ReadDir(inputPath)
	if err != nil {
		return nil, fmt.Errorf("读取输入目录：%w", err)
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "request_log_part_") || !strings.HasSuffix(name, ".csv") {
			continue
		}
		paths = append(paths, filepath.Join(inputPath, name))
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("输入目录 %s 中未找到 request_log_part_*.csv 文件", inputPath)
	}
	return paths, nil
}

func summarizeFile(path string, filter timeRange) (map[string]*dayStat, error) {
	input, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开输入文件 %s：%w", path, err)
	}

	// 每个 part 都有独立表头，逐文件流式读取后再合并统计结果。
	stats, summarizeErr := summarizeInRange(bufio.NewReaderSize(input, 64*1024), filter)
	closeErr := input.Close()
	if summarizeErr != nil {
		return nil, fmt.Errorf("汇总输入文件 %s：%w", path, summarizeErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("关闭输入文件 %s：%w", path, closeErr)
	}
	return stats, nil
}

func summarize(input io.Reader) (map[string]*dayStat, error) {
	return summarizeInRange(input, timeRange{})
}

func summarizeInRange(input io.Reader, filter timeRange) (map[string]*dayStat, error) {
	reader := csv.NewReader(input)
	header, err := reader.Read()
	if errors.Is(err, io.EOF) {
		return nil, errors.New("CSV 文件为空")
	}
	if err != nil {
		return nil, fmt.Errorf("读取 CSV 表头：%w", err)
	}

	columns, err := findColumns(header)
	if err != nil {
		return nil, err
	}
	reader.FieldsPerRecord = len(header)
	reader.ReuseRecord = true

	days := make(map[string]*dayStat)
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("读取 CSV 数据：%w", err)
		}

		line, _ := reader.FieldPos(0)
		timestamp := strings.TrimSpace(record[columns.time])
		parsedTime, err := time.ParseInLocation(timeLayout, timestamp, beijingLocation)
		if err != nil {
			return nil, fmt.Errorf("第 %d 行：解析时间 %q：%w", line, timestamp, err)
		}
		if !filter.contains(parsedTime) {
			continue
		}

		model := strings.TrimSpace(record[columns.model])
		price, ok := modelPrices[model]
		if !ok {
			return nil, fmt.Errorf("第 %d 行：未知模型 %q，请先在 modelPrices 中配置刊例价", line, model)
		}

		inputTokens, err := parseTokens(record, columns.input, "输入 Tokens", line)
		if err != nil {
			return nil, err
		}
		outputTokens, err := parseTokens(record, columns.output, "输出 Tokens", line)
		if err != nil {
			return nil, err
		}
		cachedTokens, err := parseTokens(record, columns.cached, "Cached Tokens", line)
		if err != nil {
			return nil, err
		}
		write5mTokens, err := parseTokens(record, columns.write5m, "写缓存 Tokens(5min)", line)
		if err != nil {
			return nil, err
		}
		write1hTokens, err := parseTokens(record, columns.write1h, "写缓存 Tokens(1h)", line)
		if err != nil {
			return nil, err
		}

		// 输入 Tokens 包含缓存命中和两档缓存写入 Tokens，计费前需要扣除。
		if cachedTokens > inputTokens ||
			write5mTokens > inputTokens-cachedTokens ||
			write1hTokens > inputTokens-cachedTokens-write5mTokens {
			return nil, fmt.Errorf("第 %d 行：缓存命中与缓存写入 Tokens 之和大于输入 Tokens", line)
		}

		usage := tokenUsage{
			regularInput: inputTokens - cachedTokens - write5mTokens - write1hTokens,
			output:       outputTokens,
			cached:       cachedTokens,
			write5m:      write5mTokens,
			write1h:      write1hTokens,
		}
		date := parsedTime.Format("2006-01-02")
		stat := days[date]
		if stat == nil {
			stat = new(dayStat)
			days[date] = stat
		}
		stat.add(usage, 1, price.cost(usage))
	}

	return days, nil
}

func findColumns(header []string) (columnSet, error) {
	var columns columnSet
	if len(header) > 0 {
		header[0] = strings.TrimPrefix(header[0], "\xef\xbb\xbf")
	}

	positions := make(map[string]int, len(header))
	for index, name := range header {
		name = strings.TrimSpace(name)
		if _, exists := positions[name]; exists {
			return columns, fmt.Errorf("CSV 表头存在重复列 %q", name)
		}
		positions[name] = index
	}

	required := []struct {
		name   string
		target *int
	}{
		{name: "模型", target: &columns.model},
		{name: "时间", target: &columns.time},
		{name: "输入 Tokens", target: &columns.input},
		{name: "输出 Tokens", target: &columns.output},
		{name: "Cached Tokens", target: &columns.cached},
		{name: "写缓存 Tokens(5min)", target: &columns.write5m},
		{name: "写缓存 Tokens(1h)", target: &columns.write1h},
	}
	for _, column := range required {
		index, ok := positions[column.name]
		if !ok {
			return columns, fmt.Errorf("CSV 缺少必需列 %q", column.name)
		}
		*column.target = index
	}
	return columns, nil
}

func parseTokens(record []string, index int, name string, line int) (uint64, error) {
	text := strings.TrimSpace(record[index])
	if text == "" {
		log.Warn().Msgf("第 %d 行：%s 为空，已按 0 处理", line, name)
		return 0, nil
	}
	value, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("第 %d 行：解析 %s 的值 %q：%w", line, name, text, err)
	}
	return value, nil
}

func writeCSV(output io.Writer, days map[string]*dayStat) error {
	writer := csv.NewWriter(output)
	if err := writer.Write([]string{
		"日期", "请求数", "普通输入 Tokens", "输出 Tokens", "Cached Tokens",
		"写缓存 Tokens(5min)", "写缓存 Tokens(1h)", "总费用(元)",
	}); err != nil {
		return fmt.Errorf("写入 CSV 表头：%w", err)
	}

	var total dayStat
	for _, date := range slices.Sorted(maps.Keys(days)) {
		stat := days[date]
		if err := writeStat(writer, date, stat); err != nil {
			return err
		}
		total.add(stat.tokens, stat.requests, stat.cost)
	}
	if err := writeStat(writer, "合计", &total); err != nil {
		return err
	}

	writer.Flush()
	if err := writer.Error(); err != nil {
		return fmt.Errorf("写入 CSV：%w", err)
	}
	return nil
}

func writeStat(writer *csv.Writer, date string, stat *dayStat) error {
	if err := writer.Write([]string{
		date,
		strconv.FormatUint(stat.requests, 10),
		strconv.FormatUint(stat.tokens.regularInput, 10),
		strconv.FormatUint(stat.tokens.output, 10),
		strconv.FormatUint(stat.tokens.cached, 10),
		strconv.FormatUint(stat.tokens.write5m, 10),
		strconv.FormatUint(stat.tokens.write1h, 10),
		stat.cost.StringFixed(7),
	}); err != nil {
		return fmt.Errorf("写入 CSV 数据：%w", err)
	}
	return nil
}
