"use client";

import { useEffect } from "react";
import { useRouter } from "next/navigation";

export function CaseEventStream({ caseId }: Readonly<{ caseId: string }>) {
  const router = useRouter();

  useEffect(() => {
    const stream = new EventSource(`/api/expedientes/${caseId}/eventos`);
    let refreshTimer: ReturnType<typeof setTimeout> | undefined;

    function refreshOverview() {
      if (refreshTimer !== undefined) return;
      refreshTimer = setTimeout(() => {
        refreshTimer = undefined;
        router.refresh();
      }, 250);
    }

    stream.addEventListener("case.updated", refreshOverview);
    stream.addEventListener("activity.created", refreshOverview);
    return () => {
      stream.close();
      clearTimeout(refreshTimer);
    };
  }, [caseId, router]);

  return null;
}
