"use client";
import { use } from "react";
import { TrainingPage } from "@multica/views/training";
export default function Page({ params }: { params: Promise<{ id: string }> }) {
  const { id } = use(params);
  return <TrainingPage jobId={id} />;
}
