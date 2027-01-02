import { changeRole, disableOwner } from "@/api/client";
import { Link } from "@/components/carried-links";
import { StatusBadge } from "@/components/StatusBadge";
import { StatusMark } from "@/components/StatusMark";
import { nameErrors } from "@/lib/access-answers";
import { statusRank } from "@/lib/account-status";
import { cn } from "@/lib/cn";
import { fmtStampYear, parseInstant } from "@/lib/format";
import { roleLabel, roleRank } from "@/lib/roles";

import type { Owner } from "@/api/client";
import type { ServiceAccountResponse } from "@/api/types.gen";
import type { DataColumn, DataTableHandle } from "@/components/DataTable";
import type { ConfirmTask, FormTask } from "@/components/TaskDialog";
import type { Expiry, Status } from "@/lib/account-status";
import type { Role } from "@/lib/roles";
import type { LinkProps } from "react-router";

/** The note of an account or a token that the configuration declares, which only an active one carries. */
export function declaredNoteOf(isDeclared: boolean, status: Status): string | undefined {
  return isDeclared && status === "Active" ? "Declared in configuration" : undefined;
}

// A table quiets a muted row by wrapping its cells, so a name takes the ink only outside that wrapper.
const NAME_INK = "not-in-[.text-ink-muted]:text-ink";

export interface NameCellProps {
  name: string;
  /** Makes the name a link; `state` goes with it. */
  to?: LinkProps["to"];
  state?: LinkProps["state"];
  /** Muted words under the name. */
  note?: string;
}

/** Names the row of a table of accounts or tokens. */
export function NameCell({ name, to, state, note }: NameCellProps) {
  return (
    <>
      {to === undefined ? (
        <span className={NAME_INK}>{name}</span>
      ) : (
        <Link
          to={to}
          state={state}
          className={cn(
            "rounded hover:underline hover:underline-offset-2 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus-ring",
            NAME_INK,
          )}
        >
          {name}
        </Link>
      )}
      {note === undefined ? undefined : (
        <span className="block text-body-sm text-ink-muted">{note}</span>
      )}
    </>
  );
}

export interface ExpiryCellProps {
  expiry: Expiry;
}

/** Shows when a token or an account loses access, with the attention mark when `expiry` carries one. */
export function ExpiryCell({ expiry }: ExpiryCellProps) {
  if (expiry.mark === undefined) {
    return expiry.text;
  }
  return (
    <StatusMark
      mark="needs"
      // Keeps the hidden words inside the table's scrolling frame.
      className="relative"
      label={
        <>
          {expiry.text}
          {expiry.mark === "soon" ? <span className="sr-only"> Expires soon</span> : undefined}
        </>
      }
    />
  );
}

/** The role column of a table of people or service accounts. */
export function roleColumn<Row extends { role: Role | null }>(): DataColumn<Row> {
  return {
    id: "role",
    label: "Role",
    value: (row) => roleRank(row.role),
    cell: (row) => roleLabel(row.role),
  };
}

/** The status column of a table of people, service accounts, or tokens. */
export function statusColumn<Row>(statusOf: (row: Row) => Status): DataColumn<Row> {
  return {
    id: "status",
    label: "Status",
    value: (row) => statusRank(statusOf(row)),
    cell: (row) => <StatusBadge status={statusOf(row)} />,
  };
}

/** The last-use column of a table of service accounts or tokens. */
export function lastUsedColumn<Row extends { last_used_at: string | null }>(): DataColumn<Row> {
  return {
    id: "used",
    label: "Last used",
    value: (row) => parseInstant(row.last_used_at),
    cell: (row) => (row.last_used_at === null ? "Never" : fmtStampYear(row.last_used_at)),
  };
}

/** What the form of a new person and that of a new service account ask, and how they check it. */
export const NEW_ACCOUNT_FORM: Pick<FormTask, "fields" | "validate"> = {
  fields: [
    { id: "name", kind: "text", label: "Name", value: "" },
    { id: "role", kind: "role", label: "Role", value: "viewer" },
  ],
  validate: ({ name }) => nameErrors(name),
};

/** The dialog that changes the role of a person or a service account; `text` is a line over the choice. */
export function changeRoleTask({
  owner,
  name,
  role,
  text,
  announce,
}: {
  owner: Owner;
  name: string;
  role: Role | null;
  text?: string;
  announce?: DataTableHandle["announce"];
}): FormTask {
  return {
    title: `Change role of ${name}`,
    text,
    button: "Change role",
    fields: [{ id: "role", kind: "role", label: "Role", value: role ?? "" }],
    run: async (values) => {
      // The dialog sends nothing until one of the offered roles is chosen.
      await changeRole(owner, values.role as Role);
      return { id: owner.id, name };
    },
    onDone: announce && (({ id, name }) => announce(id, `Role of ${name} changed`)),
  };
}

/** The dialog that changes the role of a service account, from its row or from its page. */
export function changeAccountRoleTask(
  { id, name, role }: ServiceAccountResponse,
  announce?: DataTableHandle["announce"],
): FormTask {
  return changeRoleTask({ owner: { collection: "service-accounts", id }, name, role, announce });
}

/** The dialog that disables a service account, saying how many of its tokens stop with it. */
export function disableAccountTask(
  account: ServiceAccountResponse,
  announce?: DataTableHandle["announce"],
): ConfirmTask {
  const count = account.active_token_count;
  const ending =
    count === 0
      ? ""
      : `${count} active ${count === 1 ? "token stops" : "tokens stop"} working at once. `;
  return {
    title: `Disable ${account.name}?`,
    text: `${ending}This is permanent, and the name stays taken.`,
    button: "Disable service account",
    run: async () => {
      await disableOwner({ collection: "service-accounts", id: account.id });
      return { id: account.id, name: account.name };
    },
    onDone: announce && (({ id, name }) => announce(id, `${name} is disabled`)),
  };
}
