import { useRef } from "react";

import { ApiError, createUser, disableOwner, issueUserLink } from "@/api/client";
import { queryKeys, useReadAgain, useStateQuery, useUsersQuery } from "@/api/queries";
import {
  changeRoleTask,
  NameCell,
  NEW_ACCOUNT_FORM,
  roleColumn,
  statusColumn,
} from "@/components/account-parts";
import { AdminOnly, ScreenMessage } from "@/components/AdminOnly";
import { DataTable } from "@/components/DataTable";
import { ScreenHeader } from "@/components/ScreenHeader";
import { PrimaryAction, useTaskDialog } from "@/components/TaskDialog";
import { isRefusedAnswer } from "@/lib/access-answers";
import { PEOPLE_STATUS_FILTER, personStatus } from "@/lib/account-status";
import { fmtStampYear } from "@/lib/format";
import { roleLabel } from "@/lib/roles";

import type { LinkResponse, UserResponse } from "@/api/types.gen";
import type { DataColumn, DataTableHandle, RowAction } from "@/components/DataTable";
import type { Outcome } from "@/components/TaskDialog";
import type { Role } from "@/lib/roles";

const TITLE = "People";

function linkOutcome(
  { id, name }: UserResponse,
  kind: "Invite" | "Reset",
  { link, expires_at }: LinkResponse,
): Outcome {
  const line = `Works once, until ${fmtStampYear(expires_at)}. Pass it on yourself, Sortie does not send it.`;
  return {
    id,
    name,
    secret: { title: `${kind} link for ${name}`, noun: "Link", value: link, line },
  };
}

// The person exists by now and the server's text does not say so, so any failure but a refusal
// has to read like a create that got no answer.
async function issueFirstLink(user: UserResponse): Promise<LinkResponse> {
  try {
    return await issueUserLink(user);
  } catch (error) {
    throw isRefusedAnswer(error) ? error : new ApiError(0, null, null);
  }
}

function People() {
  const { data, errorUpdateCount } = useUsersQuery();
  const callerName = useStateQuery().data?.caller.user_name;
  const { dialog, openForm, openConfirm } = useTaskDialog(useReadAgain([queryKeys.users()]));
  const table = useRef<DataTableHandle>(null);

  const isSelf = (user: UserResponse) => user.name === callerName;
  const announce = (id: string, message: string) => table.current?.announce(id, message);

  const invite = (opener: HTMLElement) => {
    openForm(
      {
        title: "Invite person",
        button: "Create invite link",
        isCreate: true,
        ...NEW_ACCOUNT_FORM,
        run: async ({ name, role }) => {
          const user = await createUser({ name, role: role as Role });
          return linkOutcome(user, "Invite", await issueFirstLink(user));
        },
        onDone: ({ id, name }) => announce(id, `${name} is invited`),
      },
      opener,
    );
  };

  const changeRole = (user: UserResponse, opener: HTMLElement) => {
    openForm(
      changeRoleTask({
        owner: { collection: "users", id: user.id },
        name: user.name,
        role: user.role,
        text: isSelf(user)
          ? "With a lower role you can no longer open this page, and you cannot change it back yourself."
          : undefined,
        announce,
      }),
      opener,
    );
  };

  const resetLink = (user: UserResponse, opener: HTMLElement) => {
    const whose = isSelf(user) ? "your" : `${user.name}'s`;
    openForm(
      {
        title: `Create a reset link for ${user.name}?`,
        text: `For a lost invite or a forgotten password. Once used, it ends ${whose} old password, sessions and personal tokens. An earlier unused link stops working.`,
        button: "Create reset link",
        fields: [],
        run: async () => linkOutcome(user, "Reset", await issueUserLink(user)),
      },
      opener,
    );
  };

  const disable = (user: UserResponse, opener: HTMLElement) => {
    openConfirm(
      {
        title: `Disable ${user.name}?`,
        text: isSelf(user)
          ? `You are signed out and your tokens stop working at once. This is permanent, and the name ${user.name} stays taken.`
          : `${user.name} is signed out and their tokens stop working at once. This is permanent, and the name stays taken.`,
        button: "Disable person",
        run: async () => {
          await disableOwner({ collection: "users", id: user.id });
          return { id: user.id, name: user.name };
        },
        onDone: isSelf(user) ? undefined : ({ id, name }) => announce(id, `${name} is disabled`),
      },
      opener,
    );
  };

  const columns: DataColumn<UserResponse>[] = [
    {
      id: "name",
      label: "Name",
      value: (user) => user.name,
      cell: (user) => <NameCell name={user.name} note={isSelf(user) ? "You" : undefined} />,
    },
    roleColumn(),
    statusColumn(personStatus),
  ];

  const actionsOf = (user: UserResponse): RowAction[] =>
    user.disabled
      ? []
      : [
          { label: "Change role", run: (opener) => changeRole(user, opener) },
          { label: "Reset link", run: (opener) => resetLink(user, opener) },
          { label: "Disable", run: (opener) => disable(user, opener) },
        ];

  return (
    <div className="flex flex-col">
      <ScreenHeader
        title={TITLE}
        actions={
          data === undefined ? undefined : <PrimaryAction label="Invite person" onOpen={invite} />
        }
        className="[&>p]:hidden"
      />
      {data === undefined ? (
        <ScreenMessage hasFailed={errorUpdateCount > 0} />
      ) : (
        <DataTable
          ref={table}
          label={TITLE}
          noun="person"
          rows={data.users}
          columns={columns}
          defaultSort={{ id: "name", direction: "ascending" }}
          search={{
            placeholder: "Search people",
            textsOf: (user) => [user.name, roleLabel(user.role)],
          }}
          filters={[PEOPLE_STATUS_FILTER]}
          nameOf={(user) => user.name}
          isMuted={(user) => user.disabled}
          actionsOf={actionsOf}
        />
      )}
      {dialog}
    </div>
  );
}

/** Lists the people for an administrator, who invites them, changes their role, and disables them. */
export function PeopleScreen() {
  return (
    <AdminOnly title={TITLE}>
      <People />
    </AdminOnly>
  );
}
