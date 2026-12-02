import { Check, ChevronDown, GitBranch, GitCommitHorizontal, Search, Tag } from "lucide-react";
import { type ReactNode, useId, useState } from "react";
import { useTranslation } from "react-i18next";

import { Button } from "@/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { ScrollArea } from "@/components/ui/scroll-area";
import { displayedRef, tagPickerRoute } from "@/lib/ref-picker";
import { cn } from "@/lib/utils";

export type RefType = "branch" | "tag" | "commit";

const ITEM_CLASS =
  "flex w-full items-center gap-2 rounded-sm px-2 py-1.5 text-left text-sm hover:bg-(--color-surface) focus-visible:bg-(--color-surface) focus-visible:outline-none";

type Tab = "branches" | "tags";
type RefLink = (ref: string, className: string, children: ReactNode) => ReactNode;

type PickerProps = {
  current: string;
  type: RefType;
  branches: string[];
  tags?: string[];
  label?: string;
  renderLink: RefLink;
};

// RefPicker switches the branch or tag displayed by a page.
export function RefPicker(props: PickerProps) {
  const { current, type, tags, label } = props;
  const { t } = useTranslation();
  const id = useId();
  const [open, setOpen] = useState(false);
  const [tab, setTab] = useState<Tab>(type === "tag" ? "tags" : "branches");
  const [filter, setFilter] = useState("");

  function changeOpen(next: boolean) {
    setOpen(next);
    if (!next) setFilter("");
  }

  return (
    <Popover open={open} onOpenChange={changeOpen}>
      <PickerTrigger current={current} type={type} label={label} />
      <PopoverContent
        align="start"
        collisionPadding={16}
        className="flex max-h-(--radix-popover-content-available-height) flex-col w-80 max-w-[calc(100vw-2rem)] p-0"
      >
        <FilterInput
          filter={filter}
          onFilter={setFilter}
          label={t(tags ? "repo.filter_branch_and_tag" : "repo.pulls.filter_branch")}
        />
        {tags && <PickerTabs id={id} tab={tab} onTab={setTab} />}
        <PickerList {...props} id={id} tab={tab} filter={filter} onSelect={() => changeOpen(false)} />
      </PopoverContent>
    </Popover>
  );
}

type ListProps = PickerProps & { id: string; tab: Tab; filter: string; onSelect: () => void };

function PickerList({ id, tab, filter, current, type, branches, tags, renderLink, onSelect }: ListProps) {
  const { t } = useTranslation();
  const active = tab === "tags" && tags ? "tag" : "branch";
  const term = filter.trim().toLowerCase();
  const refs = (tab === "tags" && tags ? tags : branches).filter((ref) => ref.toLowerCase().includes(term));
  const branchNames = new Set(branches);
  const selected = active === type ? displayedRef(current, type) : undefined;
  return (
    <ScrollArea
      role={tags ? "tabpanel" : undefined}
      id={`${id}-list`}
      aria-labelledby={tags ? `${id}-${tab}-tab` : undefined}
      className="max-h-72"
    >
      <div className="p-1">
        {refs.length ? (
          <ul>
            {refs.map((ref) => (
              <li key={ref} onClick={onSelect}>
                {renderLink(
                  active === "tag" ? tagPickerRoute(ref, branchNames) : ref,
                  ITEM_CLASS,
                  <Choice name={ref} selected={ref === selected} />,
                )}
              </li>
            ))}
          </ul>
        ) : (
          <p className="px-2 py-4 text-center text-sm text-(--color-muted-foreground)">{t("repo.pulls.no_results")}</p>
        )}
      </div>
    </ScrollArea>
  );
}

function Choice({ name, selected }: { name: string; selected: boolean }) {
  return (
    <>
      <Check className={cn("size-4 shrink-0", !selected && "invisible")} aria-hidden />
      <span className="min-w-0 break-all">{name}</span>
    </>
  );
}

function PickerTrigger({ current, type, label }: Pick<PickerProps, "current" | "type" | "label">) {
  const { t } = useTranslation();
  const Icon = type === "branch" ? GitBranch : type === "tag" ? Tag : GitCommitHorizontal;
  return (
    <PopoverTrigger asChild>
      <Button variant="outline" size="sm" className="max-w-full min-w-0">
        <Icon className="size-4 shrink-0" aria-hidden />
        <span className="text-(--color-muted-foreground)">
          {label ?? (type === "branch" ? t("repo.branch") : type === "tag" ? t("repo.tag") : t("repo.tree"))}:
        </span>
        <span className="min-w-0 truncate font-semibold">{displayedRef(current, type)}</span>
        <ChevronDown className="size-4 shrink-0" aria-hidden />
      </Button>
    </PopoverTrigger>
  );
}

function FilterInput({
  filter,
  onFilter,
  label,
}: {
  filter: string;
  onFilter: (value: string) => void;
  label: string;
}) {
  return (
    <div className="relative border-b border-(--color-border) p-2">
      <Search
        className="pointer-events-none absolute top-1/2 left-4 size-4 -translate-y-1/2 text-(--color-muted-foreground)"
        aria-hidden
      />
      <input
        value={filter}
        onChange={(e) => onFilter(e.target.value)}
        placeholder={`${label}...`}
        aria-label={label}
        autoFocus
        className="block w-full rounded-md border border-(--color-input) bg-(--color-field) py-1.5 pr-3 pl-8 text-sm outline-none placeholder:text-(--color-muted-foreground) focus-visible:border-(--color-ring) focus-visible:ring-1 focus-visible:ring-(--color-ring)"
      />
    </div>
  );
}

function PickerTabs({ id, tab, onTab }: { id: string; tab: Tab; onTab: (value: Tab) => void }) {
  const { t } = useTranslation();
  const tabs = [
    { key: "branches", label: t("repo.branches") },
    { key: "tags", label: t("repo.tags") },
  ] as const;
  return (
    <div className="border-b border-(--color-border) px-2 py-1.5">
      <div role="tablist" aria-label={t("repo.filter_branch_and_tag")} className="glass-control glass-tabs flex gap-1">
        {tabs.map((item) => (
          <button
            key={item.key}
            type="button"
            role="tab"
            id={`${id}-${item.key}-tab`}
            aria-selected={tab === item.key}
            aria-controls={`${id}-list`}
            onClick={() => onTab(item.key)}
            className={cn(
              "cursor-pointer rounded-md px-3 py-1 text-sm",
              tab === item.key
                ? "bg-(--color-surface) font-semibold text-(--color-foreground)"
                : "text-(--color-muted-foreground) hover:text-(--color-foreground)",
            )}
          >
            {item.label}
          </button>
        ))}
      </div>
    </div>
  );
}
