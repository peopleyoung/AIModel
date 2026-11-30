package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/multica-ai/multica/server/internal/assetimport"
	"github.com/spf13/cobra"
)

func init() {
	command := &cobra.Command{Use: "import-directory", Short: "Preview and confirm a node-local directory under an operator-allowed root"}
	assetCmd.AddCommand(command)
	var policyFile, alias, relative, role, output, assetID, versionID string
	preview := &cobra.Command{Use: "preview", Short: "Read and hash source files without copying or changing the catalog", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if err := requireHumanLocalCommand("asset import-directory"); err != nil {
			return err
		}
		if err := requireAssetOperator(); err != nil {
			return err
		}
		if output == "" {
			return fmt.Errorf("--output must name a new private plan file")
		}
		client, err := newAPIClient(cmd)
		if err != nil {
			return err
		}
		policy, err := assetimport.LoadPolicy(policyFile)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 24*time.Hour)
		defer cancel()
		target := assetimport.Target{ServerURL: client.BaseURL, WorkspaceID: client.WorkspaceID, AssetID: assetID, VersionID: versionID}
		plan, err := assetimport.Preview(ctx, client, target, policy, alias, relative, role)
		if err != nil {
			return err
		}
		if err = assetimport.WritePrivateJSON(output, plan); err != nil {
			return err
		}
		var bytes int64
		for _, f := range plan.Files {
			bytes += *f.SizeBytes
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"files": len(plan.Files), "bytes": bytes, "plan": output, "digest": plan.Digest, "source_files_copied": false, "human_review": "unknown"})
	}}
	preview.Flags().StringVar(&alias, "root", "", "Root alias from the operator policy")
	preview.Flags().StringVar(&relative, "path", ".", "Directory relative to the configured root")
	preview.Flags().StringVar(&role, "role", "data", "File role, for example data, annotation or weights")
	preview.Flags().StringVar(&output, "output", "", "New private preview plan file (must not exist)")
	preview.Flags().StringVar(&assetID, "asset-id", "", "Destination asset UUID")
	preview.Flags().StringVar(&versionID, "version-id", "", "Destination draft version UUID")
	commit := &cobra.Command{Use: "commit <plan-file>", Short: "Confirm a preview; rerun the same plan to resume durable file uploads", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if err := requireHumanLocalCommand("asset import-directory"); err != nil {
			return err
		}
		if err := requireAssetOperator(); err != nil {
			return err
		}
		client, err := newAPIClient(cmd)
		if err != nil {
			return err
		}
		policy, err := assetimport.LoadPolicy(policyFile)
		if err != nil {
			return err
		}
		var plan assetimport.Plan
		if err = assetimport.ReadPrivateJSON(args[0], &plan, 1<<20); err != nil {
			return err
		}
		target := plan.Target
		target.ServerURL = client.BaseURL
		target.WorkspaceID = client.WorkspaceID
		ctx, cancel := context.WithTimeout(cmd.Context(), 24*time.Hour)
		defer cancel()
		result, err := assetimport.Commit(ctx, client, target, policy, plan, func(name string, sent, total int64) {
			fmt.Fprintf(cmd.ErrOrStderr(), "%s: %d/%d bytes\n", name, sent, total)
		})
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	}}
	command.PersistentFlags().StringVar(&policyFile, "roots-file", os.Getenv("ASSET_IMPORT_ROOTS_FILE"), "Private operator-provisioned JSON root policy on this node")
	command.AddCommand(preview, commit)
}
