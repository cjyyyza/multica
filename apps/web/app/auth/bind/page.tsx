"use client";

import { Suspense } from "react";
import { useSearchParams } from "next/navigation";
import { ExternalIdentityBindPage } from "@multica/views/auth";

function ExternalIdentityBindPageContent() {
  const searchParams = useSearchParams();
  const token = searchParams.get("token");
  return <ExternalIdentityBindPage token={token} />;
}

export default function Page() {
  return (
    <Suspense fallback={null}>
      <ExternalIdentityBindPageContent />
    </Suspense>
  );
}
