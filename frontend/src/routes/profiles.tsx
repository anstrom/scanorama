import { useState, useCallback, useEffect, useRef } from "react";
import { Plus, Pencil, Trash2, X, SlidersHorizontal, Copy } from "lucide-react";
import { SortHeader } from "../components/sort-header";
import type { SortOrder } from "../components/sort-header";
import { Button } from "../components/button";
import { DetailDrawer } from "../components/detail-drawer";
import { useProfile, useProfiles, useDeleteProfile, useCloneProfile, useProfileStats } from "../api/hooks/use-profiles";
import { useToast } from "../components/toast-provider";
import { Skeleton, PaginationBar } from "../components";
import { TableMessage } from "../components/data-table";
import { ProfileFormModal } from "../components/profile-form-modal";
import { useCan } from "../lib/permissions";
import { usePageClamp } from "../hooks/use-page-clamp";
import { useOpenItem } from "../hooks/use-open-item";
import { useTableKeyNav } from "../hooks/use-table-key-nav";
import { tableStyles } from "../lib/table-styles";
import { formatRelativeTime, formatAbsoluteTime, shownPageCount, cn, overLimit } from "../lib/utils";
import { copyName, MAX_NEW_PROFILE_NAME } from "../lib/profile-name";
import { LengthError } from "../components/length-error";
import type { components } from "../api/types";
import { ColumnToggle } from "../components/column-toggle";
import type { ColumnDef } from "../components/column-toggle";

type ProfileResponse = components["schemas"]["handlers.ProfileResponse"] & {
  /** true when this is a built-in template profile (read-only, cannot be edited or deleted) */
  default?: boolean;
};

const PAGE_SIZE = 25;

// ── Column definitions ────────────────────────────────────────────────────────

const PROFILE_COLUMNS: ColumnDef[] = [
  { key: "name", label: "Name", alwaysVisible: true },
  { key: "scan_type", label: "Scan Type", alwaysVisible: true },
  { key: "ports", label: "Ports" },
  { key: "description", label: "Description" },
  { key: "last_used", label: "Last Used" },
  { key: "updated", label: "Updated" },
];

// ── Helpers ───────────────────────────────────────────────────────────────────

const SCAN_TYPE_LABELS: Record<string, string> = {
  connect: "Connect (-sT)",
  syn: "SYN stealth (-sS)",
  ack: "ACK (-sA)",
  udp: "UDP (-sU)",
  aggressive: "Aggressive (-sS -sV -A)",
  comprehensive: "Comprehensive (-sS -sV --script=default)",
};

const SCAN_TYPE_SHORT_LABELS: Record<string, string> = {
  connect: "Connect",
  syn: "SYN",
  ack: "ACK",
  udp: "UDP",
  aggressive: "Aggressive",
  comprehensive: "Comprehensive",
};

// ── Skeleton rows ─────────────────────────────────────────────────────────────

function SkeletonRows({ colVis }: { colVis: Record<string, boolean> }) {
  return (
    <>
      {Array.from({ length: 6 }).map((_, i) => (
        <tr key={i} className="border-b border-border">
          <td className="px-4 py-2.5">
            <Skeleton className="h-3 w-32" />
          </td>
          <td className="px-4 py-2.5">
            <Skeleton className="h-3 w-20" />
          </td>
          {colVis.ports && (
            <td className="px-4 py-2.5">
              <Skeleton className="h-3 w-28 font-mono" />
            </td>
          )}
          {colVis.description && (
            <td className="px-4 py-2.5">
              <Skeleton className="h-3 w-40" />
            </td>
          )}
          {colVis.last_used && (
            <td className="px-4 py-2.5">
              <Skeleton className="h-3 w-16" />
            </td>
          )}
          {colVis.updated && (
            <td className="px-4 py-2.5">
              <Skeleton className="h-3 w-16" />
            </td>
          )}
        </tr>
      ))}
    </>
  );
}

// ── Meta row helper ───────────────────────────────────────────────────────────

function MetaRow({ label, value }: { label: string; value: React.ReactNode }) {
  return (
    <div className="flex gap-2 text-xs">
      <span className="text-text-muted w-32 shrink-0">{label}</span>
      <span className="text-text-secondary break-all">{value ?? "\u2014"}</span>
    </div>
  );
}

// ── Profile detail panel ──────────────────────────────────────────────────────

interface ProfileDetailPanelProps {
  profile: ProfileResponse;
  onClose: () => void;
  onForked?: (profile: ProfileResponse) => void;
  /** When true the edit modal opens immediately on mount (used after fork). */
  initiallyEditing?: boolean;
}

function ProfileDetailPanel({
  profile: initialProfile,
  onClose,
  onForked,
  initiallyEditing = false,
}: ProfileDetailPanelProps) {
  const [showDeleteConfirm, setShowDeleteConfirm] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [showEditModal, setShowEditModal] = useState(initiallyEditing);
  const [showCloneDialog, setShowCloneDialog] = useState(false);
  const { data: stats } = useProfileStats(initialProfile.id);
  const [cloneName, setCloneName] = useState("");

  const { mutateAsync: deleteProfile, isPending: isDeleting } =
    useDeleteProfile();
  const { mutateAsync: cloneProfile, isPending: isCloning } = useCloneProfile();

  const { toast } = useToast();
  const p = initialProfile;
  const canEdit = useCan("PUT", `/profiles/${p.id ?? ""}`);
  const canClone = useCan("POST", `/profiles/${p.id ?? ""}/clone`);
  const canDelete = useCan("DELETE", `/profiles/${p.id ?? ""}`);
  // Templates can only be forked; user profiles can also be edited and deleted.
  const hasActions = p.default ? canClone : canEdit || canClone || canDelete;
  const cloneNameTooLong = overLimit(cloneName, MAX_NEW_PROFILE_NAME);

  async function handleDelete() {
    setActionError(null);
    try {
      await deleteProfile(p.id ?? "");
      toast.success("Profile deleted");
      onClose();
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Delete failed.";
      setActionError(msg);
      setShowDeleteConfirm(false);
      toast.error(msg);
    }
  }

  function openCloneDialog() {
    setCloneName(copyName(p.name ?? ""));
    setShowCloneDialog(true);
    setActionError(null);
  }

  async function handleClone(e: React.FormEvent) {
    e.preventDefault();
    const trimmed = cloneName.trim();
    if (!trimmed || cloneNameTooLong) return;
    setActionError(null);
    try {
      const forked = await cloneProfile({ id: p.id ?? "", name: trimmed });
      toast.success("Profile forked successfully");
      setShowCloneDialog(false);
      onClose();
      if (forked && onForked) onForked(forked);
    } catch (err) {
      const apiErr = err as { message?: string; error?: string };
      const msg =
        apiErr.message ?? apiErr.error ?? "Failed to clone profile.";
      setActionError(msg);
      toast.error(msg);
    }
  }

  return (
    <>
      <DetailDrawer label="Profile details" onClose={onClose}>
        {/* Header */}
        <div className="flex items-start justify-between gap-3 px-5 py-4 border-b border-border shrink-0">
          <div className="flex flex-col gap-1.5 min-w-0">
            <p className="text-xs text-text-muted">Profile</p>
            <p className="text-sm font-medium text-text-primary truncate">
              {p.name ?? "\u2014"}
            </p>
            <div className="flex items-center gap-1.5 flex-wrap">
              {p.scan_type && (
                <span className="inline-flex items-center px-1.5 py-0.5 rounded text-[11px] font-medium bg-accent/15 text-accent">
                  {SCAN_TYPE_SHORT_LABELS[p.scan_type] ?? p.scan_type}
                </span>
              )}
              {p.default && (
                <span className="inline-flex items-center px-1.5 py-0.5 rounded text-[11px] font-medium bg-surface-raised text-text-muted border border-border">
                  Template
                </span>
              )}
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close panel"
            className="shrink-0 p-1 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Action bar */}
        {hasActions && (
          <div className="flex items-center gap-2 px-5 py-3 border-b border-border shrink-0 flex-wrap">
            {p.default ? (
              /* Template profiles: Fork only (no edit or delete) */
              canClone && (
                <Button
                  variant="secondary"
                  onClick={openCloneDialog}
                  className="text-xs h-7 px-3"
                >
                  <Copy className="h-3 w-3 mr-1" />
                  Fork
                </Button>
              )
            ) : (
              /* User profiles: Edit, Clone, Delete */
              <>
                {canEdit && (
                  <Button
                    variant="secondary"
                    onClick={() => setShowEditModal(true)}
                    className="text-xs h-7 px-3"
                  >
                    <Pencil className="h-3 w-3 mr-1" />
                    Edit
                  </Button>
                )}

                {canClone && (
                  <Button
                    variant="secondary"
                    onClick={openCloneDialog}
                    className="text-xs h-7 px-3"
                  >
                    <Copy className="h-3 w-3 mr-1" />
                    Clone
                  </Button>
                )}
              </>
            )}

            {showCloneDialog && (
              <form
                onSubmit={(e) => void handleClone(e)}
                onKeyDown={(e) => {
                  // Escape here cancels the fork, not the whole drawer.
                  if (e.key !== "Escape") return;
                  e.preventDefault();
                  setShowCloneDialog(false);
                }}
                className="flex items-center gap-2 w-full mt-1"
              >
                <div className="flex-1 flex flex-col gap-1">
                  <input
                    type="text"
                    value={cloneName}
                    onChange={(e) => setCloneName(e.target.value)}
                    autoFocus
                    placeholder="New profile name"
                    className="w-full px-2 py-1 text-xs rounded border border-border bg-surface text-text-primary focus:outline-none focus:ring-1 focus:ring-border"
                  />
                  <LengthError label="Name" value={cloneName} max={MAX_NEW_PROFILE_NAME} />
                </div>
                <Button
                  type="submit"
                  loading={isCloning}
                  className="text-xs h-7 px-3"
                  disabled={!cloneName.trim() || cloneNameTooLong}
                >
                  {p.default ? "Fork" : "Clone"}
                </Button>
                <button
                  type="button"
                  onClick={() => setShowCloneDialog(false)}
                  className="text-xs text-text-muted hover:text-text-secondary"
                >
                  Cancel
                </button>
              </form>
            )}

            {!p.default && canDelete && (
              showDeleteConfirm ? (
                <div className="flex items-center gap-2 ml-auto">
                  <span className="text-xs text-text-muted">
                    Delete this profile?
                  </span>
                  <button
                    type="button"
                    onClick={() => setShowDeleteConfirm(false)}
                    className="text-xs text-text-muted hover:text-text-secondary"
                  >
                    Cancel
                  </button>
                  <Button
                    variant="danger"
                    onClick={() => void handleDelete()}
                    loading={isDeleting}
                    className="text-xs h-7 px-3"
                  >
                    Delete
                  </Button>
                </div>
              ) : (
                <button
                  type="button"
                  onClick={() => setShowDeleteConfirm(true)}
                  className="ml-auto flex items-center gap-1 text-xs text-text-muted hover:text-danger transition-colors"
                >
                  <Trash2 className="h-3 w-3" />
                  Delete
                </button>
              )
            )}

            {actionError && (
              <p className="w-full text-[11px] text-danger mt-0.5">
                {actionError}
              </p>
            )}
          </div>
        )}

        {/* Body */}
        <div className="flex-1 overflow-y-auto px-5 py-4 space-y-6">
          {/* Configuration */}
          <section>
            <h3 className="text-xs font-medium text-text-primary mb-3 flex items-center gap-1.5">
              <SlidersHorizontal className="h-3.5 w-3.5 text-text-muted" />
              Configuration
            </h3>
            <div className="space-y-2">
              <MetaRow
                label="Scan type"
                value={
                  p.scan_type
                    ? (SCAN_TYPE_LABELS[p.scan_type] ?? p.scan_type)
                    : undefined
                }
              />
              <MetaRow
                label="Ports"
                value={
                  p.ports ? (
                    <span className="font-mono">{p.ports}</span>
                  ) : undefined
                }
              />
              <MetaRow label="Description" value={p.description} />
              <MetaRow label="ID" value={p.id} />
            </div>
          </section>

          {/* Usage stats */}
          <section>
            <h3 className="text-xs font-medium text-text-primary mb-3">
              Usage
            </h3>
            <div className="space-y-2">
              <MetaRow
                label="Total scans"
                value={stats ? String(stats.total_scans) : undefined}
              />
              <MetaRow
                label="Unique networks"
                value={stats ? String(stats.unique_hosts) : undefined}
              />
              <MetaRow
                label="Last used"
                value={
                  stats?.last_used
                    ? formatRelativeTime(stats.last_used)
                    : stats
                      ? "Never"
                      : undefined
                }
              />
              {stats?.avg_hosts_found != null && (
                <MetaRow
                  label="Avg hosts found"
                  value={stats.avg_hosts_found.toFixed(1)}
                />
              )}
            </div>
          </section>

          {/* Timestamps */}
          <section>
            <h3 className="text-xs font-medium text-text-primary mb-3">
              Timestamps
            </h3>
            <div className="space-y-2">
              <MetaRow
                label="Created at"
                value={
                  p.created_at ? formatAbsoluteTime(p.created_at) : undefined
                }
              />
              <MetaRow
                label="Updated at"
                value={
                  p.updated_at ? formatAbsoluteTime(p.updated_at) : undefined
                }
              />
            </div>
          </section>
        </div>
      </DetailDrawer>

      {/* Edit modal -- rendered outside the panel div so z-index stacking works */}
      {showEditModal && (
        <ProfileFormModal
          mode="edit"
          initial={{
            id: p.id,
            name: p.name,
            description: p.description,
            scan_type: p.scan_type,
            ports: p.ports,
            udp_scan: p.udp_scan,
            os_family: p.os_family,
          }}
          onClose={() => setShowEditModal(false)}
          onSaved={() => setShowEditModal(false)}
        />
      )}
    </>
  );
}

// ── Profiles page ─────────────────────────────────────────────────────────────

export function ProfilesPage() {
  const [page, setPage] = useState(1);
  const [search, setSearch] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [sortBy, setSortBy] = useState("name");
  const [sortOrder, setSortOrder] = useState<SortOrder>("asc");
  const { openId, openItem, closeItem } = useOpenItem("/profiles");
  // A profile just forked opens in the editor, before any query has it.
  const [forkedProfile, setForkedProfile] = useState<ProfileResponse | null>(
    null,
  );
  const openFork = forkedProfile?.id === openId ? forkedProfile : null;
  // Once the user leaves the fork, it opens like any other profile.
  const openForkId = openFork?.id;
  useEffect(() => {
    if (!openForkId) return;
    return () =>
      setForkedProfile((prev) => (prev?.id === openForkId ? null : prev));
  }, [openForkId]);
  const [showCreateModal, setShowCreateModal] = useState(false);
  const canCreate = useCan("POST", "/profiles");
  const [colVis, setColVis] = useState<Record<string, boolean>>(() =>
    Object.fromEntries(PROFILE_COLUMNS.map((c) => [c.key, true])),
  );

  const toggleCol = useCallback((key: string) => {
    const col = PROFILE_COLUMNS.find((c) => c.key === key);
    if (col?.alwaysVisible) return;
    setColVis((prev) => ({ ...prev, [key]: !prev[key] }));
  }, []);

  const visibleColCount =
    PROFILE_COLUMNS.filter((c) => colVis[c.key] !== false).length + 1; // +1 for actions

  const handleSort = useCallback(
    (column: string) => {
      if (sortBy === column) {
        setSortOrder((o) => (o === "asc" ? "desc" : "asc"));
      } else {
        setSortBy(column);
        setSortOrder("asc");
      }
      setPage(1);
    },
    [sortBy],
  );

  // Debounce name search
  const debounceRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const handleSearchInput = useCallback(
    (value: string) => {
      setSearch(value);
      if (debounceRef.current) clearTimeout(debounceRef.current);
      debounceRef.current = setTimeout(() => {
        setDebouncedSearch(value);
        setPage(1);
      }, 300);
    },
    [],
  );

  const { data, isLoading, isFetching, isError } = useProfiles({
    page,
    page_size: PAGE_SIZE,
    sort_by: sortBy,
    sort_order: sortOrder,
    ...(debouncedSearch.trim() ? { search: debouncedSearch.trim() } : {}),
  });
  usePageClamp(page, setPage, { data, isFetching });

  const profiles = data?.data ?? [];
  const pagination = data?.pagination;
  const totalPages = pagination?.total_pages ?? 1;
  const shownPages = shownPageCount(page, totalPages, isError);

  // The drawer shows the current server data, not the row as it was clicked.
  // The profile query covers a profile that an edit moved off this page.
  const { data: fetchedProfile } = useProfile(openId);
  const openProfile: ProfileResponse | null | undefined = openId
    ? (fetchedProfile ?? profiles.find((p) => p.id === openId) ?? openFork)
    : null;

  const { containerProps, isFocused, setFocusedIndex, rowProps } = useTableKeyNav({
    items: profiles,
    onActivate: (profile) => openItem(profile.id),
  });

  // Sorted from a header inside the table, the highlight would sit on another row.
  useEffect(() => {
    setFocusedIndex(-1);
  }, [sortBy, sortOrder, setFocusedIndex]);

  return (
    <div className="flex flex-col gap-4 h-full">
      {/* Toolbar */}
      <div className="flex items-center gap-3 flex-wrap">
        {/* Search */}
        <div className="relative flex-1 min-w-48 max-w-64">
          <input
            type="text"
            value={search}
            onChange={(e) => handleSearchInput(e.target.value)}
            placeholder="Search by name…"
            aria-label="Search by name…"
            className={cn(
              "w-full pl-3 pr-3 py-1.5 text-xs rounded border border-border",
              "bg-surface text-text-primary placeholder:text-text-muted",
              "focus:outline-none focus:ring-1 focus:ring-border",
            )}
          />
        </div>

        {/* Spacer */}
        <div className="flex-1" />

        {/* Column toggle */}
        <ColumnToggle
          columns={PROFILE_COLUMNS}
          visibility={colVis}
          onToggle={toggleCol}
        />

        {/* Create profile */}
        {canCreate && (
          <Button
            onClick={() => setShowCreateModal(true)}
            className="text-xs h-7 px-3"
          >
            <Plus className="h-3 w-3 mr-1" />
            Create Profile
          </Button>
        )}
      </div>

      {/* Table */}
      <div
        {...containerProps}
        aria-label="Profiles table"
        className={cn("flex-1 overflow-auto rounded border border-border", tableStyles.region)}
      >
        <table className="w-full text-xs border-collapse min-w-160">
          <thead>
            <tr className="bg-surface-raised border-b border-border text-left">
              <SortHeader
                label="Name"
                column="name"
                sortBy={sortBy}
                sortOrder={sortOrder}
                onSort={handleSort}
                className="px-4 py-2.5"
              />
              <SortHeader
                label="Scan Type"
                column="scan_type"
                sortBy={sortBy}
                sortOrder={sortOrder}
                onSort={handleSort}
                className="px-4 py-2.5"
              />
              {colVis.ports && (
                <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">
                  Ports
                </th>
              )}
              {colVis.description && (
                <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">
                  Description
                </th>
              )}
              {colVis.last_used && (
                <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">
                  Last Used
                </th>
              )}
              {colVis.updated && (
                <SortHeader
                  label="Updated"
                  column="updated_at"
                  sortBy={sortBy}
                  sortOrder={sortOrder}
                  onSort={handleSort}
                  className="px-4 py-2.5"
                />
              )}
            </tr>
          </thead>
          <tbody>
            {isLoading ? (
              <SkeletonRows colVis={colVis} />
            ) : isError && profiles.length === 0 ? (
              <TableMessage colSpan={visibleColCount} tone="danger">
                Failed to load profiles.
              </TableMessage>
            ) : profiles.length === 0 ? (
              <tr>
                <td
                  colSpan={visibleColCount}
                  className="px-4 py-10 text-center text-text-muted"
                >
                  No profiles found.
                </td>
              </tr>
            ) : (
              profiles.map((profile, idx) => (
                <tr
                  key={profile.id}
                  {...rowProps(idx)}
                  onClick={() => {
                    openItem(profile.id);
                    setFocusedIndex(idx);
                  }}
                  className={cn(
                    "border-b border-border cursor-pointer transition-colors",
                    "hover:bg-surface-raised",
                    openId === profile.id && "bg-accent/8",
                    isFocused(idx) && tableStyles.rowFocused,
                  )}
                >
                  <td className="px-4 py-2.5 text-text-primary font-medium truncate max-w-45">
                    {profile.name ?? "\u2014"}
                  </td>
                  <td className="px-4 py-2.5 text-text-secondary">
                    {profile.scan_type
                      ? (SCAN_TYPE_SHORT_LABELS[profile.scan_type] ??
                        profile.scan_type)
                      : "\u2014"}
                  </td>
                  {colVis.ports && (
                    <td className="px-4 py-2.5 font-mono text-text-secondary">
                      {/* The width sits on a block: table cells ignore max-width. */}
                      <div className="truncate max-w-48" title={profile.ports}>
                        {profile.ports || "\u2014"}
                      </div>
                    </td>
                  )}
                  {colVis.description && (
                    <td className="px-4 py-2.5 text-text-secondary truncate max-w-50">
                      {profile.description ?? "\u2014"}
                    </td>
                  )}
                  {colVis.last_used && (
                    <td className="px-4 py-2.5 text-text-muted whitespace-nowrap">
                      {profile.last_used ? (
                        formatRelativeTime(profile.last_used)
                      ) : (
                        <span className="text-text-muted">—</span>
                      )}
                    </td>
                  )}
                  {colVis.updated && (
                    <td className="px-4 py-2.5 text-text-muted whitespace-nowrap">
                      {profile.updated_at
                        ? formatRelativeTime(profile.updated_at)
                        : "\u2014"}
                    </td>
                  )}
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>

      {/* Pagination */}
      {!isLoading && shownPages > 1 && (
        <PaginationBar
          page={page}
          totalPages={shownPages}
          onPrev={() => setPage((p) => Math.max(1, p - 1))}
          onNext={() => setPage((p) => Math.min(totalPages, p + 1))}
        />
      )}

      {/* Profile detail panel */}
      {openProfile && (
        <ProfileDetailPanel
          key={openProfile.id}
          profile={openProfile}
          onClose={closeItem}
          onForked={(forked) => { if (openItem(forked.id)) setForkedProfile(forked); }}
          initiallyEditing={openFork !== null}
        />
      )}

      {/* Create modal */}
      {showCreateModal && (
        <ProfileFormModal
          mode="create"
          onClose={() => setShowCreateModal(false)}
        />
      )}
    </div>
  );
}
