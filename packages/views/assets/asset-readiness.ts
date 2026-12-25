import type { Asset, AssetVersion } from "@multica/core/assets";

export type AssetReadiness =
  | "archived"
  | "verification_failed"
  | "review_rejected"
  | "draft"
  | "approved"
  | "published";

export type AssetReadinessTone = "neutral" | "destructive" | "success" | "info";

export function deriveAssetReadiness(
  asset: Pick<Asset, "archivedAt">,
  version: Pick<AssetVersion, "publicationStatus" | "verificationStatus" | "reviewStatus">,
): AssetReadiness {
  if (asset.archivedAt !== null) return "archived";
  if (version.verificationStatus === "failed") return "verification_failed";
  if (version.reviewStatus === "rejected") return "review_rejected";
  if (version.publicationStatus === "draft") return "draft";
  if (
    version.publicationStatus === "published" &&
    version.verificationStatus === "verified" &&
    version.reviewStatus === "approved"
  ) {
    return "approved";
  }
  return "published";
}

export function getAssetReadinessTone(readiness: AssetReadiness): AssetReadinessTone {
  switch (readiness) {
    case "verification_failed":
    case "review_rejected":
      return "destructive";
    case "approved":
      return "success";
    case "published":
      return "info";
    case "archived":
    case "draft":
    default:
      return "neutral";
  }
}

export function getAssetReadinessBadgeClass(readiness: AssetReadiness): string {
  switch (getAssetReadinessTone(readiness)) {
    case "destructive":
      return "border-destructive/30 bg-destructive/10 text-destructive";
    case "success":
      return "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400";
    case "info":
      return "border-sky-500/30 bg-sky-500/10 text-sky-700 dark:text-sky-400";
    case "neutral":
    default:
      return "border-border bg-muted/60 text-muted-foreground";
  }
}
