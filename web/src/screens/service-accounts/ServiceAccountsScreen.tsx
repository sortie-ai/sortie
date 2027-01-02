import { useRef } from "react";
import { useLocation } from "react-router";

import { createServiceAccount } from "@/api/client";
import { queryKeys, useReadAgain, useServiceAccountsQuery } from "@/api/queries";
import {
  changeAccountRoleTask,
  declaredNoteOf,
  disableAccountTask,
  ExpiryCell,
  lastUsedColumn,
  NameCell,
  NEW_ACCOUNT_FORM,
  roleColumn,
  statusColumn,
} from "@/components/account-parts";
import { AdminOnly, ScreenMessage } from "@/components/AdminOnly";
import { useNavigate } from "@/components/carried-links";
import { DataTable } from "@/components/DataTable";
import { ScreenHeader } from "@/components/ScreenHeader";
import { PrimaryAction, useTaskDialog } from "@/components/TaskDialog";
import {
  ACCOUNT_STATUS_FILTER,
  accountExpiry,
  accountStatus,
  isFixedAccount,
} from "@/lib/account-status";
import { accountLinkOf } from "@/lib/issue-link";
import { roleLabel } from "@/lib/roles";

import type { ServiceAccountResponse } from "@/api/types.gen";
import type { DataColumn, DataTableHandle, RowAction } from "@/components/DataTable";
import type { Role } from "@/lib/roles";

const TITLE = "Service accounts";

function ServiceAccounts() {
  const { data, errorUpdateCount } = useServiceAccountsQuery();
  const location = useLocation();
  const navigate = useNavigate();
  const { dialog, openForm, openConfirm } = useTaskDialog(
    useReadAgain([queryKeys.serviceAccounts()]),
  );
  const table = useRef<DataTableHandle>(null);

  const announce = (id: string, message: string) => table.current?.announce(id, message);

  const openAccount = (id: string) => {
    const { to, state } = accountLinkOf(id, location);
    void navigate(to, { state });
  };

  const create = (opener: HTMLElement) => {
    openForm(
      {
        title: "Create service account",
        button: "Create service account",
        isCreate: true,
        ...NEW_ACCOUNT_FORM,
        run: async ({ name, role }) => {
          const account = await createServiceAccount({ name, role: role as Role });
          return { id: account.id, name: account.name };
        },
        onDone: ({ id }) => openAccount(id),
      },
      opener,
    );
  };

  const columns: DataColumn<ServiceAccountResponse>[] = [
    {
      id: "name",
      label: "Name",
      value: (account) => account.name,
      cell: (account) => (
        <NameCell
          name={account.name}
          {...accountLinkOf(account.id, location)}
          note={declaredNoteOf(account.declared, accountStatus(account))}
        />
      ),
    },
    roleColumn(),
    statusColumn(accountStatus),
    lastUsedColumn(),
    {
      id: "expires",
      label: "Token expires",
      value: (account) => accountExpiry(account).sortsBy,
      cell: (account) => <ExpiryCell expiry={accountExpiry(account)} />,
    },
  ];

  const actionsOf = (account: ServiceAccountResponse): RowAction[] => {
    const view = { label: "View tokens", run: () => openAccount(account.id) };
    return isFixedAccount(account)
      ? [view]
      : [
          view,
          {
            label: "Change role",
            run: (opener) => openForm(changeAccountRoleTask(account, announce), opener),
          },
          {
            label: "Disable",
            run: (opener) => openConfirm(disableAccountTask(account, announce), opener),
          },
        ];
  };

  return (
    <div className="flex flex-col">
      <ScreenHeader
        title={TITLE}
        actions={
          data === undefined ? undefined : (
            <PrimaryAction label="Create service account" onOpen={create} />
          )
        }
        className="[&>p]:hidden"
      />
      {data === undefined ? (
        <ScreenMessage hasFailed={errorUpdateCount > 0} />
      ) : (
        <DataTable
          ref={table}
          label={TITLE}
          noun="service account"
          empty="No service account yet."
          rows={data.service_accounts}
          columns={columns}
          defaultSort={{ id: "name", direction: "ascending" }}
          search={{
            placeholder: "Search service accounts",
            textsOf: (account) => [account.name, roleLabel(account.role)],
          }}
          filters={[ACCOUNT_STATUS_FILTER]}
          nameOf={(account) => account.name}
          isMuted={(account) => account.disabled}
          actionsOf={actionsOf}
        />
      )}
      {dialog}
    </div>
  );
}

/** Lists the service accounts for an administrator, who creates them, changes their role, and disables them. */
export function ServiceAccountsScreen() {
  return (
    <AdminOnly title={TITLE}>
      <ServiceAccounts />
    </AdminOnly>
  );
}
