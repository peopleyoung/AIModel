import { useParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { AnnotationWorkbench } from "@multica/views/annotations";
import { annotationTaskOptions } from "@multica/core/annotations";
import { useWorkspaceId } from "@multica/core/hooks";
import { useDocumentTitle } from "@/hooks/use-document-title";

export function AnnotationWorkbenchPage() {
  const { id } = useParams<{ id: string }>();
  const wsId = useWorkspaceId();
  const { data } = useQuery(annotationTaskOptions(wsId, id ?? ""));
  useDocumentTitle(data?.task.title ?? "Annotations");
  return id ? <AnnotationWorkbench taskId={id} /> : null;
}
