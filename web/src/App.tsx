import { Route, Routes, useLocation } from "react-router-dom";
import { ToastProvider } from "./components/ui/Toast";
import { RequireAuth } from "./components/layout/RequireAuth";
import Login from "./pages/Login";
import Dashboard from "./pages/Dashboard";
import Instances from "./pages/Instances";
import Logs from "./pages/Logs";
import Actions from "./pages/Actions";
import Settings from "./pages/Settings";
import NotFound from "./pages/NotFound";

function Guarded({ children }: { children: React.ReactNode }) {
  const location = useLocation();
  return (
    <RequireAuth key={location.pathname}>
      {children}
    </RequireAuth>
  );
}

export default function App() {
  return (
    <ToastProvider>
      <Routes>
        <Route path="/login" element={<Login />} />
        <Route path="/" element={<Guarded><Dashboard /></Guarded>} />
        <Route path="/instances" element={<Guarded><Instances /></Guarded>} />
        <Route path="/logs" element={<Guarded><Logs /></Guarded>} />
        <Route path="/actions" element={<Guarded><Actions /></Guarded>} />
        <Route path="/settings" element={<Guarded><Settings /></Guarded>} />
        <Route path="*" element={<NotFound />} />
      </Routes>
    </ToastProvider>
  );
}
