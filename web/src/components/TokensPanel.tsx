import { useRef } from "react";

import {
  declaredNoteOf,
  ExpiryCell,
  lastUsedColumn,
  NameCell,
  statusColumn,
} from "@/components/account-parts";
import { DataTable } from "@/components/DataTable";
import { Panel } from "@/components/Panel";
import { PrimaryAction, useTaskDialog } from "@/components/TaskDialog";
import { nameErrors } from "@/lib/access-answers";
import { statusRank, TOKEN_STATUS_FILTER, tokenExpiry, tokenStatus } from "@/lib/account-status";
import { fmtStampYear, parseInstant } from "@/lib/format";
import { roleLabel, roleRank, ROLES } from "@/lib/roles";
import {
  DEFAULT_EXPIRY,
  EXPIRY_CHOICES,
  expiryOf,
  lastDayProblem,
  replacementOf,
  today,
} from "@/lib/token-expiry";

import type {
  ApiTokenResponse,
  IssueAPITokenRequest,
  IssuedAPITokenResponse,
} from "@/api/types.gen";
import type { DataColumn, DataTableHandle, RowAction } from "@/components/DataTable";
import type { FormValues } from "@/components/TaskDialog";
import type { Role } from "@/lib/roles";

const TITLE = "API tokens";

// The order in force until a column sorts the rows.
function inStartOrder(a: ApiTokenResponse, b: ApiTokenResponse): number {
  return (
    statusRank(tokenStatus(a)) - statusRank(tokenStatus(b)) ||
    a.name.localeCompare(b.name, "en", { sensitivity: "base" }) ||
    (parseInstant(b.created_at) ?? 0) - (parseInstant(a.created_at) ?? 0)
  );
}

const COLUMNS: readonly DataColumn<ApiTokenResponse>[] = [
  {
    id: "name",
    label: "Name",
    value: (token) => token.name,
    cell: (token) => (
      <NameCell name={token.name} note={declaredNoteOf(token.declared, tokenStatus(token))} />
    ),
  },
  {
    id: "role",
    label: "Role limit",
    // No limit grants the whole role of the owner, so it sorts above every limit.
    value: (token) => (token.role === null ? ROLES.length : roleRank(token.role)),
    cell: (token) => (token.role === null ? "Same as owner" : roleLabel(token.role)),
  },
  statusColumn(tokenStatus),
  {
    id: "created",
    label: "Created",
    value: (token) => parseInstant(token.created_at),
    cell: (token) => (token.created_at === null ? "Not recorded" : fmtStampYear(token.created_at)),
  },
  {
    id: "expires",
    label: "Expires",
    value: (token) => parseInstant(token.expires_at),
    cell: (token) => <ExpiryCell expiry={tokenExpiry(token)} />,
  },
  lastUsedColumn(),
];

function createdFact(token: ApiTokenResponse): string {
  return token.created_at === null ? "not recorded" : fmtStampYear(token.created_at);
}

function formProblems({ name, expires, date }: FormValues): Record<string, string> {
  const wrongDay = expires === "custom" ? lastDayProblem(date) : undefined;
  return { ...nameErrors(name), ...(wrongDay === undefined ? {} : { date: wrongDay }) };
}

interface TokenForm {
  title: string;
  text?: string;
  start: { name: string; role: Role | ""; expires: string; date: string };
}

export interface TokensPanelProps {
  /** The loaded list only, never a placeholder for one still being read. */
  tokens: readonly ApiTokenResponse[];
  /** The highest role limit on offer. */
  ownerRole: Role | null;
  /** `false` for a declared or a disabled owner, whose tokens can only be revoked. */
  canCreate: boolean;
  create: (body: IssueAPITokenRequest) => Promise<IssuedAPITokenResponse>;
  revoke: (tokenId: string) => Promise<void>;
  /** Reads the tokens and the owner again; resolves when done, also after a failed read. */
  readAgain: () => Promise<void>;
}

/** Lists the API tokens of one owner, and creates, replaces, and revokes them. */
export function TokensPanel({
  tokens,
  ownerRole,
  canCreate,
  create,
  revoke,
  readAgain,
}: TokensPanelProps) {
  const tableRef = useRef<DataTableHandle>(null);
  const { dialog, openForm, openConfirm } = useTaskDialog(readAgain);

  const openTokenForm = ({ title, text, start }: TokenForm, opener: HTMLElement) => {
    const limits = ROLES.slice(0, (roleRank(ownerRole) ?? -1) + 1);
    openForm(
      {
        title,
        text,
        button: "Create token",
        isCreate: true,
        fields: [
          { id: "name", kind: "text", label: "Name", value: start.name },
          {
            id: "role",
            kind: "select",
            label: "Role limit",
            value: start.role,
            options: [{ value: "", label: "Same as owner" }, ...limits],
          },
          {
            id: "expires",
            kind: "select",
            label: "Expires",
            value: start.expires,
            options: EXPIRY_CHOICES,
          },
          {
            id: "date",
            kind: "date",
            label: "Last day",
            value: start.date,
            min: today(),
            isShown: (values) => values.expires === "custom",
          },
        ],
        validate: formProblems,
        run: async ({ name, role, expires, date }) => {
          const issued = await create({
            name,
            // The select offers no value but a role and the empty one, which the API refuses.
            role: role === "" ? undefined : (role as Role),
            expires_at: expiryOf(expires, date),
          });
          return {
            id: issued.id,
            name: issued.name,
            secret: {
              title: `Token ${issued.name} created`,
              noun: "Token",
              value: issued.token,
              line: "Copy it now. It is not shown again.",
            },
          };
        },
        onDone: ({ id, name }) => tableRef.current?.announce(id, `${name} is created`),
      },
      opener,
    );
  };

  const openRevoke = (token: ApiTokenResponse, opener: HTMLElement) => {
    const lastUse = token.last_used_at === null ? "never" : fmtStampYear(token.last_used_at);
    openConfirm(
      {
        title: `Revoke ${token.name}?`,
        text: "Anything that uses this token stops working at once. This cannot be undone.",
        facts: [`Created ${createdFact(token)}`, `Last used ${lastUse}`],
        button: "Revoke token",
        run: async () => {
          await revoke(token.id);
          return { id: token.id, name: token.name };
        },
        onDone: ({ id, name }) => tableRef.current?.announce(id, `${name} is revoked`),
      },
      opener,
    );
  };

  const actionsOf = (token: ApiTokenResponse): RowAction[] => {
    const status = tokenStatus(token);
    const actions: RowAction[] = [];
    if (status !== "Revoked" && canCreate && !token.declared) {
      actions.push({
        label: "Replace",
        run: (opener) =>
          openTokenForm(
            {
              title: `Replace ${token.name}`,
              text:
                status === "Active"
                  ? "The current token keeps working until you revoke it."
                  : undefined,
              start: replacementOf(token, ownerRole),
            },
            opener,
          ),
      });
    }
    if (status === "Active") {
      actions.push({ label: "Revoke", run: (opener) => openRevoke(token, opener) });
    }
    return actions;
  };

  const nameOf = (token: ApiTokenResponse) =>
    tokens.some((other) => other.id !== token.id && other.name === token.name)
      ? `${token.name}, created ${createdFact(token)}`
      : token.name;

  return (
    <Panel
      title={TITLE}
      className="gap-md!"
      right={
        canCreate ? (
          <PrimaryAction
            label="Create token"
            onOpen={(opener) =>
              openTokenForm(
                { title: "Create token", start: { name: "", role: "", ...DEFAULT_EXPIRY } },
                opener,
              )
            }
          />
        ) : undefined
      }
    >
      <DataTable
        ref={tableRef}
        label={TITLE}
        noun="API token"
        empty="No API token yet."
        rows={[...tokens].sort(inStartOrder)}
        columns={COLUMNS}
        search={{ placeholder: "Search tokens", textsOf: (token) => [token.name] }}
        filters={[TOKEN_STATUS_FILTER]}
        nameOf={nameOf}
        isMuted={(token) => tokenStatus(token) !== "Active"}
        actionsOf={actionsOf}
        isWide
      />
      {dialog}
    </Panel>
  );
}
