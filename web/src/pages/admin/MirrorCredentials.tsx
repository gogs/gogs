import { useMutation } from "@tanstack/react-query";
import { useRouter } from "@tanstack/react-router";
import { Eye, EyeOff, RefreshCw } from "lucide-react";
import { type FormEvent, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { AdminPageHeader, SEGMENTED_ITEM, Segmented } from "@/components/AdminPage";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import {
  type AdminMirrorCredentialGroup,
  type AdminMirrorCredentialRepo,
  type AdminMirrorCredentials,
  updateAdminMirrorCredentials,
} from "@/lib/queries/admin";
import { toastError } from "@/lib/toast-error";
import { cn } from "@/lib/utils";

const FIT_CELL = "w-px whitespace-nowrap";
const NUMBER_CELL = "w-px text-right whitespace-nowrap tabular-nums";

// MirrorCredentials lists the credentials found in mirror repositories, grouped
// by username, password and clone domain, and updates selected repositories.
export function AdminMirrorCredentials({ data }: { data: AdminMirrorCredentials }) {
  const { t } = useTranslation();
  const router = useRouter();
  const [reveal, setReveal] = useState(false);
  const [scope, setScope] = useState<"group" | "all">("group");
  const [selectedGroupID, setSelectedGroupID] = useState<string | null>(data.groups[0]?.id ?? null);
  const [selectedRepoIDs, setSelectedRepoIDs] = useState<number[]>([]);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");

  const selectedGroup: AdminMirrorCredentialGroup | undefined =
    data.groups.find((g) => g.id === selectedGroupID) ?? data.groups[0];
  const scopedRepos: AdminMirrorCredentialRepo[] =
    scope === "group" ? (selectedGroup?.repos ?? []) : data.groups.flatMap((g) => g.repos);
  const allSelected = scopedRepos.length > 0 && selectedRepoIDs.length === scopedRepos.length;

  const update = useMutation({
    mutationFn: () => updateAdminMirrorCredentials({ repoIDs: selectedRepoIDs, username, password }),
    onSuccess: async (result) => {
      setSelectedRepoIDs([]);
      if (result.failed.length === 0) {
        toast.success(t("admin.mirror_credentials.updated", { count: result.updated.length }));
      } else {
        toast.warning(
          t("admin.mirror_credentials.partial", {
            updated: result.updated.length,
            failed: result.failed.length,
          }),
        );
      }
      await router.invalidate();
    },
    onError: (err) => toastError(err),
  });

  const selectGroup = (id: string) => {
    setSelectedGroupID(id);
    setScope("group");
    setSelectedRepoIDs([]);
  };

  const switchScope = (next: "group" | "all") => {
    setScope(next);
    setSelectedRepoIDs([]);
  };

  const toggleAll = () => {
    setSelectedRepoIDs(allSelected ? [] : scopedRepos.map((r) => r.id));
  };

  const toggleRepo = (id: number, checked: boolean) => {
    setSelectedRepoIDs((current) => (checked ? [...current, id] : current.filter((existing) => existing !== id)));
  };

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!selectedRepoIDs.length || !username.trim() || !password) return;
    if (!window.confirm(t("admin.mirror_credentials.apply_confirm", { count: selectedRepoIDs.length }))) return;
    update.mutate();
  };

  return (
    <div className="grid gap-4">
      <AdminPageHeader
        title={t("admin.mirror_credentials")}
        description={t("admin.mirror_credentials.repos", {
          count: data.repoCount,
          groups: data.total,
        })}
      >
        <Button variant="outline" size="sm" onClick={() => setReveal((v) => !v)} aria-pressed={reveal}>
          {reveal ? <EyeOff className="size-4" aria-hidden /> : <Eye className="size-4" aria-hidden />}
          {reveal ? t("admin.mirror_credentials.hide_passwords") : t("admin.mirror_credentials.show_passwords")}
        </Button>
        <Button variant="outline" size="sm" onClick={() => void router.invalidate()}>
          <RefreshCw className="size-4" aria-hidden />
          {t("admin.refresh")}
        </Button>
      </AdminPageHeader>
      <p className="text-sm text-(--color-muted-foreground)">{t("admin.mirror_credentials.warning")}</p>

      <Card className="@container min-w-0 overflow-hidden">
        {data.groups.length > 0 ? (
          <Table>
            <TableHeader className="bg-(--color-surface)">
              <TableRow className="hover:bg-transparent">
                <TableHead>{t("admin.mirror_credentials.username")}</TableHead>
                <TableHead>{t("admin.mirror_credentials.password")}</TableHead>
                <TableHead>{t("admin.mirror_credentials.domain")}</TableHead>
                <TableHead className={NUMBER_CELL}>{t("admin.mirror_credentials.repo_count")}</TableHead>
                <TableHead className={NUMBER_CELL}>{t("admin.mirror_credentials.org_count")}</TableHead>
                <TableHead className={FIT_CELL} />
              </TableRow>
            </TableHeader>
            <TableBody>
              {data.groups.map((g) => (
                <TableRow
                  key={g.id}
                  className={cn(
                    "cursor-pointer",
                    scope === "group" && selectedGroup?.id === g.id && "bg-(--color-surface)",
                  )}
                  onClick={() => selectGroup(g.id)}
                >
                  <TableCell className="font-medium wrap-anywhere">
                    {g.username || t("admin.mirror_credentials.no_credentials")}
                  </TableCell>
                  <TableCell className="font-mono wrap-anywhere">
                    {g.password ? (reveal ? g.password : "••••••••") : "—"}
                  </TableCell>
                  <TableCell className="wrap-anywhere">{g.domain || "—"}</TableCell>
                  <TableCell className={NUMBER_CELL}>{g.repoCount}</TableCell>
                  <TableCell className={NUMBER_CELL}>{g.orgCount}</TableCell>
                  <TableCell className="w-px text-right">
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      onClick={(e) => {
                        e.stopPropagation();
                        selectGroup(g.id);
                      }}
                    >
                      {t("admin.mirror_credentials.view_repos")}
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        ) : (
          <p className="px-5 py-10 text-center text-sm text-(--color-muted-foreground) sm:px-6">
            {t("admin.mirror_credentials.empty")}
          </p>
        )}
      </Card>

      {data.groups.length > 0 ? (
        <>
          <Card className="@container min-w-0 overflow-hidden">
            <form onSubmit={submit} className="flex flex-wrap items-end gap-3 p-4 sm:px-5">
              <label className="grid min-w-40 flex-1 gap-1.5 text-sm font-medium">
                {t("admin.mirror_credentials.new_username")}
                <Input autoComplete="off" required value={username} onChange={(e) => setUsername(e.target.value)} />
              </label>
              <label className="grid min-w-40 flex-1 gap-1.5 text-sm font-medium">
                {t("admin.mirror_credentials.new_password")}
                <Input
                  type="password"
                  autoComplete="new-password"
                  required
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                />
              </label>
              <Button type="submit" disabled={selectedRepoIDs.length === 0 || update.isPending}>
                {update.isPending ? t("admin.mirror_credentials.applying") : t("admin.mirror_credentials.apply")}
              </Button>
              <span className="w-full text-xs text-(--color-muted-foreground)">
                {t("admin.mirror_credentials.selected_count", { count: selectedRepoIDs.length })}
              </span>
            </form>
          </Card>

          <Card className="@container min-w-0 overflow-hidden">
            <div className="flex flex-wrap items-center gap-2 border-b border-(--color-border) p-3 sm:px-5">
              <Segmented label={t("admin.mirror_credentials.scope")}>
                <button
                  type="button"
                  className={SEGMENTED_ITEM}
                  aria-current={scope === "group" ? "page" : undefined}
                  onClick={() => switchScope("group")}
                >
                  {t("admin.mirror_credentials.scope_group")}
                </button>
                <button
                  type="button"
                  className={SEGMENTED_ITEM}
                  aria-current={scope === "all" ? "page" : undefined}
                  onClick={() => switchScope("all")}
                >
                  {t("admin.mirror_credentials.scope_all")}
                </button>
              </Segmented>
              <span className="text-sm text-(--color-muted-foreground)">
                {t("admin.mirror_credentials.selected_count", { count: selectedRepoIDs.length })}
              </span>
              <Button type="button" variant="outline" size="sm" onClick={toggleAll}>
                {allSelected ? t("admin.mirror_credentials.clear_selection") : t("admin.mirror_credentials.select_all")}
              </Button>
            </div>
            <Table>
              <TableHeader className="bg-(--color-surface)">
                <TableRow className="hover:bg-transparent">
                  <TableHead className={FIT_CELL}>
                    <label className="inline-flex min-h-6 min-w-6 items-center justify-center">
                      <Checkbox
                        checked={allSelected ? true : selectedRepoIDs.length > 0 ? "indeterminate" : false}
                        onCheckedChange={toggleAll}
                        aria-label={t("admin.mirror_credentials.select_all")}
                      />
                    </label>
                  </TableHead>
                  <TableHead>{t("admin.mirror_credentials.owner")}</TableHead>
                  <TableHead>{t("admin.mirror_credentials.repository")}</TableHead>
                  <TableHead className="hidden @2xl:table-cell">{t("admin.mirror_credentials.address")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {scopedRepos.map((r) => (
                  <TableRow key={r.id}>
                    <TableCell className="w-px">
                      <label className="inline-flex min-h-6 min-w-6 items-center justify-center">
                        <Checkbox
                          checked={selectedRepoIDs.includes(r.id)}
                          onCheckedChange={(checked) => toggleRepo(r.id, checked === true)}
                          aria-label={r.fullName}
                        />
                      </label>
                    </TableCell>
                    <TableCell className="wrap-anywhere">{r.owner}</TableCell>
                    <TableCell className="font-medium wrap-anywhere">
                      {r.name}
                      <span className="block text-xs text-(--color-muted-foreground) @2xl:hidden">{r.address}</span>
                    </TableCell>
                    <TableCell className="hidden font-mono text-xs wrap-anywhere @2xl:table-cell">
                      {r.address}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </Card>
        </>
      ) : null}
    </div>
  );
}
