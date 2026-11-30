import { useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { AssetDetail } from "@multica/views/assets";
import { assetDetailOptions } from "@multica/core/assets";
import { useWorkspaceId } from "@multica/core/hooks";
import { useNavigation } from "@multica/views/navigation";
import { useT } from "@multica/views/i18n";
import { useDocumentTitle } from "@/hooks/use-document-title";
export function AssetDetailPage() {
  const { id } = useParams<{id:string}>();
  const wsId = useWorkspaceId();
  const nav = useNavigation();
  const { t } = useT("assets");
  const { data } = useQuery(assetDetailOptions(wsId, id ?? "", nav.searchParams.get("version") ?? ""));
  useDocumentTitle(data?.asset.name ?? t($ => $.title));
  return id ? <AssetDetail assetId={id} /> : null;
}
