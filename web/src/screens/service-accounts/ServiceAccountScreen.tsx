import { useParams } from "react-router";

import { createServiceAccountToken, revokeServiceAccountToken } from "@/api/client";
import {
  queryKeys,
  useReadAgain,
  useServiceAccountsQuery,
  useServiceAccountTokensQuery,
} from "@/api/queries";
import {
  changeAccountRoleTask,
  declaredNoteOf,
  disableAccountTask,
} from "@/components/account-parts";
import { AdminOnly, ScreenMessage } from "@/components/AdminOnly";
import { Parts } from "@/components/Parts";
import { ScreenHeader } from "@/components/ScreenHeader";
import { useTaskDialog } from "@/components/TaskDialog";
import { TokensPanel } from "@/components/TokensPanel";
import { Button } from "@/components/ui/button";
import { accountStatus, isFixedAccount } from "@/lib/account-status";
import { fmtStampYear } from "@/lib/format";
import { roleLabel } from "@/lib/roles";

const TITLE = "Service account";

const FACTS_BEFORE_ACTIONS = "max-md:-mt-xxs max-md:[&>div]:contents max-md:[&>div>div]:order-last";

interface AccountProps {
  id: string;
}

function Account({ id }: AccountProps) {
  const accounts = useServiceAccountsQuery();
  const tokens = useServiceAccountTokensQuery(id);
  const readAgain = useReadAgain([queryKeys.serviceAccounts(), queryKeys.serviceAccountTokens(id)]);
  const { dialog, openForm, openConfirm } = useTaskDialog(readAgain);
  const account = accounts.data?.service_accounts.find((candidate) => candidate.id === id);

  // A list read before this page opened can miss a new account. `isFetching` would say so too, but
  // also on every later refetch, which would swap the line below for "Loading" each time.
  // `isFetchedAfterMount` counts a failed read too.
  if (accounts.isSuccess && account === undefined && accounts.isFetchedAfterMount) {
    return <ScreenHeader title={TITLE} standfirst="No such service account." />;
  }
  if (account === undefined || tokens.data === undefined) {
    return (
      <>
        <ScreenHeader title={TITLE} />
        <ScreenMessage
          hasFailed={(account === undefined ? accounts : tokens).errorUpdateCount > 0}
        />
      </>
    );
  }

  const isFixed = isFixedAccount(account);
  const note = declaredNoteOf(account.declared, accountStatus(account));
  const facts = [
    roleLabel(account.role),
    accountStatus(account),
    account.last_used_at === null
      ? "Never used"
      : `Last used ${fmtStampYear(account.last_used_at)}`,
    ...(note === undefined ? [] : [note]),
  ];

  return (
    <div className="flex flex-col">
      <ScreenHeader
        title={account.name}
        standfirst={
          <Parts
            parts={facts.map((fact) => (
              <span key={fact} className="whitespace-nowrap">
                {fact}
              </span>
            ))}
          />
        }
        actions={
          isFixed ? undefined : (
            <div className="flex items-center gap-xs">
              <Button
                onClick={(event) => openForm(changeAccountRoleTask(account), event.currentTarget)}
              >
                Change role
              </Button>
              <Button
                onClick={(event) => openConfirm(disableAccountTask(account), event.currentTarget)}
              >
                Disable
              </Button>
            </div>
          )
        }
        className={`wrap-anywhere ${FACTS_BEFORE_ACTIONS}`}
      />
      <TokensPanel
        tokens={tokens.data.tokens}
        ownerRole={account.role}
        canCreate={!isFixed}
        create={(body) => createServiceAccountToken(id, body)}
        revoke={(tokenId) => revokeServiceAccountToken(id, tokenId)}
        readAgain={readAgain}
      />
      {dialog}
    </div>
  );
}

/** Shows an administrator one service account with its API tokens. */
export function ServiceAccountScreen() {
  const { id = "" } = useParams();
  return (
    <AdminOnly title={TITLE}>
      <Account key={id} id={id} />
    </AdminOnly>
  );
}
