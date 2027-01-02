import { LeaveGuard } from "../components/leave-guard";
import { SettingsCards } from "./settings/settings-cards";

/** How the inventory scans, discovers, names and keeps. Only admins may change it. */
export function SettingsPage() {
  return (
    <div className="max-w-5xl">
      <SettingsCards />
      <LeaveGuard />
    </div>
  );
}
