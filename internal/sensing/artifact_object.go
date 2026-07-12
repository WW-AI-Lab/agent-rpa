// artifact_object.go 是 ArtifactStore 的对象存储后端（service-mode 任务 4.2，
// design D5，spec service-mode「artifacts 演进为对象存储（URI 契约不变）」）。
//
// 架构约束：
//   - URI 契约单源：返回 URI 逐字 artifact://run_<id>/step<N>.png，
//     解析/校验复用 artifact.go 的 parseArtifactURI/validateRunID（同包
//     未导出函数），不另立 URI 方案（design D5：另立 URI 会破坏多模态/
//     观测/认知打包器的回读契约）。对象 key 与本地文件布局同构
//     （run_<id>/step<N>.png），跨后端搬迁不改引用。
//   - I-5 遮罩先于上传：Put 复用 artifact.go 的 maskPNG；maskRegions 非空
//     而 png 无法解码时宁失败也不上传——对象存储中绝不出现含明文凭据
//     像素的对象。
//   - 上层零改动：调用方只经 ArtifactStore 接口访问；缺省装配仍是本地
//     文件（NewArtifactStore 与默认路径未动，design D10 本地优先）。
//
// SDK 选型（design Open Questions 收敛，主 agent 决策）：
// github.com/minio/minio-go/v7——S3 兼容、单一职责 blob 客户端、
// Apache-2.0、不锁厂商；且藏在未导出 objectBackend 接口之后，可替换。
package sensing

import (
	"bytes"
	"context"
	"fmt"
	"io"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// objectBackend 是对象 blob 的最小读写面：ArtifactStore 语义（URI 契约、
// 遮罩、校验）留在 objectArtifactStore，backend 只搬运字节——minio 适配
// 与测试内存 fake 在同一接口之下可互换。
type objectBackend interface {
	putObject(key string, data []byte) error
	getObject(key string) ([]byte, error)
}

// objectArtifactStore 在任意 objectBackend 之上实现 ArtifactStore。
type objectArtifactStore struct {
	backend objectBackend
}

var _ ArtifactStore = (*objectArtifactStore)(nil)

// NewObjectArtifactStore 创建 S3 兼容对象存储 artifact 后端。
//
// I-5 边界：accessKey/secretKey 是已解引用的明文凭据——%vault:...% 占位的
// 解引用发生在装配层（cmd/praxisd 按 service 段装配时经 Vault），本函数
// 只在进程内存中把凭据交给 SDK 客户端；凭据绝不进入对象 key、URI 或
// 错误信息（错误只 wrap SDK 原因，不附加连接参数）。
func NewObjectArtifactStore(endpoint, region, bucket, accessKey, secretKey string, useSSL bool) (ArtifactStore, error) {
	client, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure: useSSL,
		Region: region,
	})
	if err != nil {
		return nil, fmt.Errorf("sensing: 对象存储客户端初始化失败: %w", err)
	}
	return &objectArtifactStore{backend: &minioBackend{client: client, bucket: bucket}}, nil
}

// Put 遮罩 maskRegions 后上传对象 run_<runID>/step<N>.png。
// 校验与遮罩语义与本地文件后端逐字一致（复用同一未导出实现）。
func (s *objectArtifactStore) Put(runID string, stepIdx int, data []byte, maskRegions []*browsernode.BoundingBox) (string, error) {
	if err := validateRunID(runID); err != nil {
		return "", err
	}
	if stepIdx < 0 {
		return "", fmt.Errorf("sensing: artifact stepIdx %d 非法（须 >= 0）", stepIdx)
	}
	if len(maskRegions) > 0 {
		masked, err := maskPNG(data, maskRegions)
		if err != nil {
			// 宁失败不裸上传（I-5）：无法解码就无法保证凭据区域被遮罩。
			return "", fmt.Errorf("sensing: artifact 上传前遮罩失败: %w", err)
		}
		data = masked
	}
	key := "run_" + runID + "/" + fmt.Sprintf("step%d.png", stepIdx)
	if err := s.backend.putObject(key, data); err != nil {
		return "", fmt.Errorf("sensing: artifact 上传失败: %w", err)
	}
	return artifactScheme + key, nil
}

// Get 按 Put 返回形态的 URI 回读对象字节。URI 校验复用 parseArtifactURI：
// 对象 key 由校验后的片段重新拼装，不信任 URI 原文。
func (s *objectArtifactStore) Get(uri string) ([]byte, error) {
	runID, name, err := parseArtifactURI(uri)
	if err != nil {
		return nil, err
	}
	data, err := s.backend.getObject("run_" + runID + "/" + name)
	if err != nil {
		return nil, fmt.Errorf("sensing: artifact 回读失败: %w", err)
	}
	return data, nil
}

// minioBackend 是 objectBackend 的 S3 兼容实现（真实网络后端）。
type minioBackend struct {
	client *minio.Client
	bucket string
}

var _ objectBackend = (*minioBackend)(nil)

func (b *minioBackend) putObject(key string, data []byte) error {
	_, err := b.client.PutObject(context.Background(), b.bucket, key,
		bytes.NewReader(data), int64(len(data)),
		minio.PutObjectOptions{ContentType: "image/png"})
	return err
}

func (b *minioBackend) getObject(key string) ([]byte, error) {
	obj, err := b.client.GetObject(context.Background(), b.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	defer obj.Close()
	return io.ReadAll(obj)
}
