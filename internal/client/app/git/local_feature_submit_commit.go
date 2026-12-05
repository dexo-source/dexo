package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// commitSubmitChanges 提交暂存区；仅在暂存区为空时暂存用户明确选择的文件。
func (w *LocalFeatureWorkflow) commitSubmitChanges(ctx context.Context, client *Client, input SubmitInput, result *SubmitResult) error {
	message := strings.TrimSpace(input.Message)
	if message == "" {
		return errors.New("提交说明不能为空")
	}
	staged, err := client.HasStagedChanges(ctx)
	if err != nil {
		return err
	}
	if !staged && len(input.Files) > 0 {
		if err := client.StageFiles(ctx, input.Files); err != nil {
			return fmt.Errorf("暂存所选文件失败: %w", err)
		}
		result.CompletedSteps = append(result.CompletedSteps, "stage_files")
		staged, err = client.HasStagedChanges(ctx)
		if err != nil {
			return err
		}
	}
	if !staged {
		return ErrNoStagedChanges
	}
	result.CompletedSteps = append(result.CompletedSteps, "check_staged_changes")
	w.logger.DebugContext(ctx, "开始本地提交", "branch", result.Branch)
	if err := client.Commit(ctx, message); err != nil {
		return fmt.Errorf("本地提交失败: %w", err)
	}
	result.CompletedSteps = append(result.CompletedSteps, "commit_"+string(result.Type))
	result.CommitID, err = client.CommitID(ctx, "HEAD")
	if err != nil {
		return fmt.Errorf("已提交，但读取提交 ID 失败: %w", err)
	}
	w.logger.InfoContext(ctx, "本地提交成功", "branch", result.Branch, "commit", result.CommitID)
	return nil
}
