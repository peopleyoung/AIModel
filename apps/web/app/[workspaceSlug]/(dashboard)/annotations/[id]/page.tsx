"use client";
import { use } from "react";
import { AnnotationWorkbench } from "@multica/views/annotations";
export default function Page({ params }: { params: Promise<{ id: string }> }) {
  const { id } = use(params);
  return <AnnotationWorkbench taskId={id} />;
}
