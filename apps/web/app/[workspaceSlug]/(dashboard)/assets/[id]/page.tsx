"use client";
import { use } from "react";
import { AssetDetail } from "@multica/views/assets";
export default function Page({ params }: { params: Promise<{ id: string }> }) {
  const { id } = use(params);
  return <AssetDetail assetId={id} />;
}
