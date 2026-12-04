import { useEffect, useState, type ReactNode } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "@/api/client";

// Blocks the page until a session proves valid; unauthenticated visitors land on
// the login route instead of reading live data.
export function RequireAuth({ children }: { children: ReactNode }) {
  const navigate = useNavigate();
  const [checked, setChecked] = useState(false);

  useEffect(() => {
    void api
      .state()
      .then(() => setChecked(true))
      .catch(() => navigate("/login", { replace: true }));
  }, [navigate]);

  if (!checked) return null;
  return <>{children}</>;
}
