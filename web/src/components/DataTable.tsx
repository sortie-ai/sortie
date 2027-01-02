import { useCallback, useEffect, useImperativeHandle, useRef, useState } from "react";
import { useLocation, useSearchParams } from "react-router";

import { EllipsisIcon, SearchIcon, XIcon } from "@/components/icons";
import { toast } from "@/components/toaster";
import { Button, buttonStyles } from "@/components/ui/button";
import { Menu, MenuItem, MenuPopup, MenuTrigger } from "@/components/ui/menu";
import { Select } from "@/components/ui/select";
import {
  SortableHead,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { useTableSort } from "@/components/use-table-sort";
import { fuzzyMatch } from "@/lib/fuzzy";

import type { SortDirection, SortValue } from "@/components/use-table-sort";
import type { KeyboardEvent, ReactNode, Ref } from "react";

const PAGE_SIZE = 25;

/** One sortable column of a {@link DataTable}. */
export interface DataColumn<Row> {
  /** Names the column in the address. */
  id: string;
  label: string;
  /** What the column sorts by; `null` sorts last in both directions. */
  value: (row: Row) => SortValue;
  cell: (row: Row) => ReactNode;
}

/** One choice of a filter. */
export interface FilterOption<Row> {
  /** The first option of a filter is its default and stays out of the address. */
  value: string;
  label: string;
  /** The adjective of the choice in the sentence of an empty table; `""` for the one that shows every row. */
  word: string;
  matches: (row: Row) => boolean;
}

/** A filter of one choice among its options, kept in the address under `param`. */
export interface TableFilter<Row> {
  param: string;
  label: string;
  options: readonly FilterOption<Row>[];
}

/** One entry of a row's menu; `run` receives the menu's button, which can take the focus back. */
export interface RowAction {
  label: string;
  run: (opener: HTMLElement) => void;
}

/** What a screen can ask of a {@link DataTable} after a change. */
export interface DataTableHandle {
  /** Toasts `message` only when the row `id` is not on screen. */
  announce: (id: string, message: string) => void;
}

export interface DataTableProps<Row extends { id: string }> {
  /** Names the results and their pages. */
  label: string;
  /** The singular of a row, in the sentence of an empty result. */
  noun: string;
  /** The sentence when there is no row at all. */
  empty?: string;
  /** Pass the loaded list only: an empty one while loading drops the asked page from the address. */
  rows: readonly Row[];
  columns: readonly DataColumn<Row>[];
  defaultSort?: { id: string; direction: SortDirection };
  search: { placeholder: string; textsOf: (row: Row) => readonly string[] };
  filters: readonly TableFilter<Row>[];
  /** Completes the name of a row's menu, "Actions for {name}". */
  nameOf: (row: Row) => string;
  isMuted: (row: Row) => boolean;
  /** A row without actions gets no menu button. */
  actionsOf: (row: Row) => readonly RowAction[];
  isWide?: boolean;
  ref?: Ref<DataTableHandle>;
}

function visibleRows<Row>(
  ordered: readonly Row[],
  isFound: (row: Row) => boolean,
  askedPage: number,
) {
  const found = ordered.filter(isFound);
  const page = Math.min(askedPage, Math.max(1, Math.ceil(found.length / PAGE_SIZE)));
  const start = (page - 1) * PAGE_SIZE;
  return { shown: found.slice(start, start + PAGE_SIZE), count: found.length, page };
}

function pageMember(page: number): string {
  return page === 1 ? "" : String(page);
}

interface RowMenuProps {
  name: string;
  actions: readonly RowAction[];
}

function RowMenu({ name, actions }: RowMenuProps) {
  const trigger = useRef<HTMLButtonElement>(null);
  const label = `Actions for ${name}`;
  return (
    <Menu>
      <MenuTrigger
        ref={trigger}
        className={buttonStyles("ghost", "w-(--size-control) px-0")}
        title="Actions"
        aria-label={label}
        data-row-menu
      >
        <EllipsisIcon />
      </MenuTrigger>
      <MenuPopup aria-label={label} align="end">
        {actions.map((action) => (
          <MenuItem
            key={action.label}
            onClick={() => {
              if (trigger.current !== null) {
                action.run(trigger.current);
              }
            }}
          >
            {action.label}
          </MenuItem>
        ))}
      </MenuPopup>
    </Menu>
  );
}

/** Draws a list with its search, filters, sortable columns, row menus, and pages, and keeps what the reader chose in the address. */
export function DataTable<Row extends { id: string }>({
  label,
  noun,
  empty,
  rows,
  columns,
  defaultSort,
  search,
  filters,
  nameOf,
  isMuted,
  actionsOf,
  isWide = false,
  ref,
}: DataTableProps<Row>) {
  const [params, setParams] = useSearchParams();
  const { state } = useLocation();
  const resultsRef = useRef<HTMLDivElement>(null);
  const fieldRef = useRef<HTMLInputElement>(null);
  const firstFilterRef = useRef<HTMLButtonElement>(null);
  const hasTurned = useRef(false);

  const query = (params.get("q") ?? "").trim();
  const [typed, setTyped] = useState(query);
  const [seenQuery, setSeenQuery] = useState(query);
  // The field follows the address only when something else changed it, so that it keeps a space just typed.
  if (seenQuery !== query) {
    setSeenQuery(query);
    if (typed.trim() !== query) {
      setTyped(query);
    }
  }

  const choices = filters.map((filter) => ({
    filter,
    chosen:
      filter.options.find((option) => option.value === params.get(filter.param)) ??
      filter.options[0],
  }));
  const isNarrowed =
    query !== "" || choices.some(({ filter, chosen }) => chosen !== filter.options[0]);

  const { rows: ordered, sort } = useTableSort(rows, columns, "sort", {
    defaultSort,
    removes: ["page"],
  });
  const askedPage = Math.max(1, Math.trunc(Number(params.get("page"))) || 1);
  const { shown, count, page } = visibleRows(
    ordered,
    (row) =>
      choices.every(({ chosen }) => chosen.matches(row)) &&
      (query === "" || fuzzyMatch(query, search.textsOf(row))),
    askedPage,
  );

  // One write per event: a second one starts from the same address and drops the first.
  const write = useCallback(
    (members: Readonly<Record<string, string>>) => {
      setParams(
        (previous) => {
          const next = new URLSearchParams(previous);
          for (const [member, value] of Object.entries(members)) {
            if (value === "") {
              next.delete(member);
            } else {
              next.set(member, value);
            }
          }
          return next;
        },
        // A replaced entry loses its state unless the write hands it on.
        { replace: true, state },
      );
    },
    [setParams, state],
  );

  const isPastEnd = askedPage > page;
  useEffect(() => {
    if (isPastEnd) {
      write({ page: pageMember(page) });
    }
  }, [isPastEnd, page, write]);

  // Scroll restoration puts the old position back when the address changes, so this waits for it.
  useEffect(() => {
    if (hasTurned.current) {
      hasTurned.current = false;
      resultsRef.current?.scrollIntoView({ block: "start" });
    }
  }, [page]);

  useImperativeHandle(
    ref,
    () => ({
      announce: (id, message) => {
        if (!resultsRef.current?.querySelector(`[data-row="${CSS.escape(id)}"]`)) {
          toast(message);
        }
      },
    }),
    [],
  );

  function setQuery(text: string) {
    setTyped(text);
    write({ q: text.trim(), page: "" });
  }

  function handleSearchKeyDown(event: KeyboardEvent<HTMLInputElement>) {
    if (event.key === "Escape" && !event.nativeEvent.isComposing) {
      setQuery("");
    }
  }

  function handleClearSearch() {
    setQuery("");
    fieldRef.current?.focus();
  }

  function handleClearFilters() {
    setTyped("");
    write({
      q: "",
      page: "",
      ...Object.fromEntries(filters.map((filter) => [filter.param, ""])),
    });
    (firstFilterRef.current ?? fieldRef.current)?.focus();
  }

  function handleTurn(next: number) {
    hasTurned.current = true;
    write({ page: pageMember(next) });
    resultsRef.current?.focus({ preventScroll: true });
  }

  function emptyText(): string {
    if (rows.length === 0 && empty !== undefined) {
      return empty;
    }
    const word = choices.map(({ chosen }) => chosen.word).find((text) => text !== "");
    const subject = `No ${word === undefined ? "" : `${word} `}${noun}`;
    return query === "" ? `${subject}.` : `${subject} matches "${query}".`;
  }

  return (
    <div className="@container flex min-w-0 flex-col gap-sm">
      {rows.length === 0 ? undefined : (
        <div className="flex flex-wrap items-center gap-sm">
          <label className="relative flex w-full min-w-0 items-center @md:w-auto">
            <span className="sr-only">{search.placeholder}</span>
            <SearchIcon className="pointer-events-none absolute left-sm text-ink-muted" />
            <input
              ref={fieldRef}
              type="text"
              placeholder={search.placeholder}
              autoComplete="off"
              autoCapitalize="none"
              spellCheck={false}
              value={typed}
              onChange={(event) => setQuery(event.target.value)}
              onKeyDown={handleSearchKeyDown}
              className="h-(--size-control) w-full max-w-full rounded-lg border border-line bg-field pr-xl pl-[calc(var(--spacing-sm)+var(--size-icon)+var(--spacing-xs))] text-body-md text-ink transition-colors duration-(--duration-feedback) placeholder:text-ink-muted hover:border-line-medium focus-visible:outline-2 focus-visible:-outline-offset-1 focus-visible:outline-focus-ring @md:w-56 @5xl:w-(--container-xs)"
            />
            {typed === "" ? undefined : (
              <button
                type="button"
                aria-label="Clear search"
                onClick={handleClearSearch}
                className="absolute right-xxs inline-grid size-6 cursor-pointer place-items-center rounded text-ink-muted hover:text-ink focus-visible:outline-2 focus-visible:outline-focus-ring"
              >
                <XIcon />
              </button>
            )}
          </label>
          {choices.map(({ filter, chosen }, index) => (
            <Select
              key={filter.param}
              ref={index === 0 ? firstFilterRef : undefined}
              label={filter.label}
              value={chosen.value}
              options={filter.options}
              onValueChange={(value) =>
                write({
                  [filter.param]: value === filter.options[0].value ? "" : value,
                  page: "",
                })
              }
            />
          ))}
          {isNarrowed && shown.length > 0 ? (
            <Button variant="ghost" onClick={handleClearFilters}>
              Clear filters
            </Button>
          ) : undefined}
        </div>
      )}
      {/* From md up the page's scroll padding already clears the header, which this margin adds to. */}
      <div
        ref={resultsRef}
        role="group"
        aria-label={label}
        tabIndex={-1}
        className="scroll-mt-20 outline-none md:scroll-mt-lg"
      >
        {shown.length === 0 ? (
          <div className="flex flex-wrap items-center gap-sm rounded-xl border border-line bg-canvas px-md py-lg text-body-md text-ink-body">
            <span>{emptyText()}</span>
            {isNarrowed && rows.length > 0 ? (
              <Button onClick={handleClearFilters}>Clear filters</Button>
            ) : undefined}
          </div>
        ) : (
          <Table frozenColumns={1} isFirstColumnKept isWide={isWide}>
            <TableHeader>
              {columns.map((column, index) => (
                <SortableHead
                  key={column.id}
                  columnId={column.id}
                  sort={sort}
                  // A table that scrolls anyway gives its leading column the full width, so a hyphenated name stays whole.
                  className={
                    index === 0 && columns.length > 3
                      ? "@max-lg:min-w-[calc(5*var(--spacing-xl)-var(--spacing-xs))]"
                      : undefined
                  }
                >
                  {column.label}
                </SortableHead>
              ))}
              <TableHead align="right" className="relative">
                <span className="sr-only">Actions</span>
              </TableHead>
            </TableHeader>
            <TableBody>
              {shown.map((row) => {
                const actions = actionsOf(row);
                return (
                  <TableRow key={row.id} data-row={row.id}>
                    {columns.map((column) => (
                      <TableCell key={column.id}>
                        {isMuted(row) ? (
                          <span className="text-ink-muted">{column.cell(row)}</span>
                        ) : (
                          column.cell(row)
                        )}
                      </TableCell>
                    ))}
                    <TableCell className="align-top">
                      <span className="-my-1.5 -mr-xs flex justify-end">
                        {actions.length === 0 ? undefined : (
                          <RowMenu name={nameOf(row)} actions={actions} />
                        )}
                      </span>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        )}
      </div>
      {count > PAGE_SIZE ? (
        <nav
          aria-label={`Pages of ${label}`}
          className="flex flex-wrap items-center gap-sm text-body-sm"
        >
          <span className="text-ink-muted tabular-nums">
            {`${(page - 1) * PAGE_SIZE + 1} to ${Math.min(page * PAGE_SIZE, count)} of ${count}`}
          </span>
          <span className="ml-auto flex gap-xs">
            <Button disabled={page === 1} onClick={() => handleTurn(page - 1)}>
              Previous
            </Button>
            <Button disabled={page * PAGE_SIZE >= count} onClick={() => handleTurn(page + 1)}>
              Next
            </Button>
          </span>
        </nav>
      ) : undefined}
    </div>
  );
}
