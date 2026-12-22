import { useState } from "react";
import { Route, Routes } from "react-router-dom";
import { ToastProvider } from "./components/ui/Toast";
import { RequireAuth } from "./components/layout/RequireAuth";
import { SplashScreen } from "./components/SplashScreen";
import Login from "./pages/Login";
import Dashboard from "./pages/Dashboard";
import Instances from "./pages/Instances";
import Permissions from "./pages/Permissions";
import Logs from "./pages/Logs";
import Actions from "./pages/Actions";
import Settings from "./pages/Settings";
import NotFound from "./pages/NotFound";
import Community from "./pages/Community";
import CommunityProfile from "./pages/CommunityProfile";

function Guarded({ children }: { children: React.ReactNode }) {
  return <RequireAuth>{children}</RequireAuth>;
}

export default function App() {
  const [splash, setSplash] = useState(true);
  return (
    <ToastProvider>
      {splash && <SplashScreen onDone={() => setSplash(false)} />}
      <Routes>
        <Route path="/login" element={<Login />} />
        <Route path="/" element={<Guarded><Dashboard /></Guarded>} />
        <Route path="/instances" element={<Guarded><Instances /></Guarded>} />
        <Route path="/permissions" element={<Guarded><Permissions /></Guarded>} />
        <Route path="/logs" element={<Guarded><Logs /></Guarded>} />
        <Route path="/actions" element={<Guarded><Actions /></Guarded>} />
        <Route path="/settings" element={<Guarded><Settings /></Guarded>} />
        <Route path="/community" element={<Guarded><Community /></Guarded>} />
        <Route path="/community/tickets" element={<Guarded><Community initialTab="tickets" /></Guarded>} />
        <Route path="/community/user/:bfid" element={<Guarded><CommunityProfile /></Guarded>} />
        <Route path="/community/post/:postId" element={<Guarded><Community /></Guarded>} />
        <Route path="*" element={<NotFound />} />
      </Routes>
    </ToastProvider>
  );
}
