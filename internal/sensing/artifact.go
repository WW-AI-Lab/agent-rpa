// artifact.go 实现 ArtifactStore（sensing.go 冻结接口）：截图 artifact 的
// 最小本地文件存储（design D5）。URI 契约 artifact://run_<id>/step<N>.png
// 冻结，配额/清理/远端后端留 M4 orchestration-governance 替换存储实现，
// 不改 URI 契约。
//
// I-5 关键约束：遮罩先于写盘。maskRegions 非空而 png 无法解码时宁可失败
// 也不裸落盘——磁盘上绝不允许出现含明文凭据像素的文件。
package sensing

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

const artifactScheme = "artifact://"

// stepFileRe 严格匹配 step<N>.png 文件名段：Get 侧只接受 Put 能产出的
// 形态，杜绝经 URI 注入任意路径。
var stepFileRe = regexp.MustCompile(`^step[0-9]+\.png$`)

type localArtifactStore struct {
	baseDir string
}

var _ ArtifactStore = (*localArtifactStore)(nil)

// NewArtifactStore 创建以 baseDir 为根目录的本地文件 artifact 存储。
func NewArtifactStore(baseDir string) ArtifactStore {
	return &localArtifactStore{baseDir: baseDir}
}

// Put 遮罩 maskRegions 后写入 <baseDir>/run_<runID>/step<N>.png。
// maskRegions 为空时字节原样落盘（Get 可逐字节往返）。
func (s *localArtifactStore) Put(runID string, stepIdx int, data []byte, maskRegions []*browsernode.BoundingBox) (string, error) {
	if err := validateRunID(runID); err != nil {
		return "", err
	}
	if stepIdx < 0 {
		return "", fmt.Errorf("sensing: artifact stepIdx %d 非法（须 >= 0）", stepIdx)
	}
	if len(maskRegions) > 0 {
		masked, err := maskPNG(data, maskRegions)
		if err != nil {
			// 宁失败不裸落盘（I-5）：无法解码就无法保证凭据区域被遮罩。
			return "", fmt.Errorf("sensing: artifact 落盘前遮罩失败: %w", err)
		}
		data = masked
	}
	dir := filepath.Join(s.baseDir, "run_"+runID)
	// 0700/0600：截图即使已遮罩仍可能含业务敏感内容，收紧可读面。
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("sensing: artifact 目录创建失败: %w", err)
	}
	name := fmt.Sprintf("step%d.png", stepIdx)
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		return "", fmt.Errorf("sensing: artifact 写入失败: %w", err)
	}
	return artifactScheme + "run_" + runID + "/" + name, nil
}

// Get 按 Put 返回形态的 URI 回读图像字节。
func (s *localArtifactStore) Get(uri string) ([]byte, error) {
	runID, name, err := parseArtifactURI(uri)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(s.baseDir, "run_"+runID, name))
	if err != nil {
		return nil, fmt.Errorf("sensing: artifact 回读失败: %w", err)
	}
	return data, nil
}

// parseArtifactURI 把 URI 还原为 (runID, 文件名)。两段各自过严格校验
// （runID 白名单字符集 + step 文件名正则），任何偏离（多段、缺 run_ 前缀、
// `..`、分隔符）都判非法——路径由校验后的片段重新拼装，不信任 URI 原文。
func parseArtifactURI(uri string) (runID, name string, err error) {
	rest, ok := strings.CutPrefix(uri, artifactScheme)
	if !ok {
		return "", "", fmt.Errorf("sensing: 非 artifact URI: %q", uri)
	}
	seg := strings.Split(rest, "/")
	if len(seg) != 2 {
		return "", "", fmt.Errorf("sensing: artifact URI 结构非法: %q", uri)
	}
	runID, ok = strings.CutPrefix(seg[0], "run_")
	if !ok {
		return "", "", fmt.Errorf("sensing: artifact URI 缺 run_ 前缀: %q", uri)
	}
	if err := validateRunID(runID); err != nil {
		return "", "", err
	}
	if !stepFileRe.MatchString(seg[1]) {
		return "", "", fmt.Errorf("sensing: artifact URI 文件段非法: %q", uri)
	}
	return runID, seg[1], nil
}

// validateRunID 白名单校验 runID 可安全用作目录名片段：只允许
// [A-Za-z0-9._-] 且不得为 "." / ".."——拒绝一切路径语义而非黑名单过滤。
func validateRunID(runID string) error {
	if runID == "" || runID == "." || runID == ".." {
		return fmt.Errorf("sensing: runID %q 非法", runID)
	}
	for _, r := range runID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '-', r == '_', r == '.':
		default:
			return fmt.Errorf("sensing: runID %q 含非法字符", runID)
		}
	}
	return nil
}

// maskPNG 解码 → 各区域像素填纯黑 → 重编码。区域矩形向外取整
// （min floor / max ceil）后与图像边界求交：宁可多遮不可漏遮（design
// 风险 4）；完全出界的区域跳过（坐标本就是截图像素坐标系，出界无像素可遮）。
func maskPNG(data []byte, regions []*browsernode.BoundingBox) ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("png 解码: %w", err)
	}
	bounds := src.Bounds()
	img := image.NewRGBA(bounds)
	draw.Draw(img, bounds, src, bounds.Min, draw.Src)
	for _, region := range regions {
		if region == nil {
			continue
		}
		rect := image.Rect(
			int(math.Floor(region.X)),
			int(math.Floor(region.Y)),
			int(math.Ceil(region.X+region.Width)),
			int(math.Ceil(region.Y+region.Height)),
		).Intersect(bounds)
		if rect.Empty() {
			continue
		}
		draw.Draw(img, rect, image.Black, image.Point{}, draw.Src)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("png 重编码: %w", err)
	}
	return buf.Bytes(), nil
}
