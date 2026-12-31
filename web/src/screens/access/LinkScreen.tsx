import { useEffect, useRef, useState } from "react";
import { Link, Navigate, useNavigate } from "react-router";

import { ApiError, exchange, getState } from "@/api/client";
import { checkAccess } from "@/api/queries";
import { AccessGate } from "@/app/AccessGate";
import { buttonStyles, Button } from "@/components/ui/button";

import {
  AuthField,
  AuthForm,
  AuthFrame,
  AuthText,
  ErrorBox,
  INSECURE_TEXT,
  LINK_STYLES,
  newPasswordError,
  problemText,
  SetupAddressCard,
  SetupCommandCard,
  SetupFileSteps,
  UNAVAILABLE_TEXT,
} from "./AuthFrame";

import type { FormAnswer } from "./AuthFrame";

type LinkKind = "setup" | "invite" | "reset";

/** How a person on the server gets another setup link. */
type SetupRoute = "command" | "file" | "stopped";

type LinkState =
  | { name: "checking" }
  | { name: "form"; userName: string }
  | { name: "dead"; route: SetupRoute }
  | { name: "insecure" }
  | { name: "unchecked"; isUnavailable: boolean }
  | { name: "saved" };

const TITLES: Record<LinkKind, string> = {
  setup: "Create the first administrator",
  invite: "Set your password",
  reset: "Set a new password",
};

const USER_NAME_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._@+-]*$/;

// The token is read as it stands, since `+`, `/`, and `=` belong to it.
function readToken(): string {
  return window.location.hash.slice(1);
}

// Replacing the entry fires no `hashchange`, so the page does not take this for a person's edit.
function removeToken(): void {
  const { pathname, search } = window.location;
  window.history.replaceState(window.history.state, "", `${pathname}${search}`);
}

function hasAnswer(error: unknown, status: number, code: string): boolean {
  return error instanceof ApiError && error.status === status && error.code === code;
}

async function readSetupRoute(): Promise<SetupRoute> {
  try {
    const { sign_in_remedy: remedy } = await getState();
    if (remedy === "stopped_setup_link") {
      return "stopped";
    }
    return remedy === "setup_file" ? "file" : "command";
  } catch (error) {
    return error instanceof ApiError && error.setup === "file" ? "file" : "command";
  }
}

async function readDeadState(kind: LinkKind): Promise<LinkState> {
  return { name: "dead", route: kind === "setup" ? await readSetupRoute() : "command" };
}

// An empty password is refused for every token, so this asks about the link and spends nothing.
async function checkLink(kind: LinkKind, token: string): Promise<LinkState> {
  try {
    await exchange({ token, password: "" });
  } catch (error) {
    if (error instanceof ApiError && error.status === 400 && error.code !== null) {
      return { name: "form", userName: error.userName ?? "" };
    }
    if (hasAnswer(error, 401, "link_not_valid")) {
      return readDeadState(kind);
    }
    if (hasAnswer(error, 403, "insecure_transport")) {
      return { name: "insecure" };
    }
    return {
      name: "unchecked",
      isUnavailable: hasAnswer(error, 503, "authentication_unavailable"),
    };
  }
  return { name: "unchecked", isUnavailable: false };
}

interface LinkFormProps {
  kind: LinkKind;
  token: string;
  userName: string;
  onEnd: (state: LinkState) => void;
}

function LinkForm({ kind, token, userName, onEnd }: LinkFormProps) {
  const navigate = useNavigate();
  const [name, setName] = useState(userName);
  const [password, setPassword] = useState("");
  const [errors, setErrors] = useState<{ name?: string; password?: string }>({});
  const [problem, setProblem] = useState<string>();
  const [isBusy, setIsBusy] = useState(false);
  const [answer, setAnswer] = useState<FormAnswer>();
  const isShown = useRef(true);
  const isSetup = kind === "setup";

  useEffect(() => {
    isShown.current = true;
    return () => {
      isShown.current = false;
    };
  }, []);

  const nameError = () => {
    if (name === "") {
      return "Enter a name.";
    }
    return USER_NAME_PATTERN.test(name)
      ? undefined
      : "Use A-Z, a-z, 0-9 and ._@+-, starting with a letter or a digit.";
  };

  const showFailure = async (error: unknown) => {
    if (hasAnswer(error, 401, "link_not_valid")) {
      onEnd(await readDeadState(kind));
      return;
    }
    if (hasAnswer(error, 403, "insecure_transport")) {
      onEnd({ name: "insecure" });
      return;
    }
    if (hasAnswer(error, 500, "session_not_started")) {
      onEnd({ name: "saved" });
      return;
    }
    if (hasAnswer(error, 400, "invalid_password_length")) {
      setErrors({ password: "A password has 15 to 256 characters." });
    } else if (hasAnswer(error, 400, "invalid_user_name")) {
      setErrors({ name: "Sortie uses this name itself. Choose another." });
    } else if (hasAnswer(error, 409, "user_name_taken")) {
      setErrors({ name: "This name is taken. A disabled user keeps its name too." });
    } else {
      setProblem(problemText(error));
    }
    setIsBusy(false);
    setAnswer({});
  };

  const handleSubmit = async () => {
    const found = {
      name: isSetup ? nameError() : undefined,
      password: newPasswordError(password),
    };
    setErrors(found);
    if (found.name !== undefined || found.password !== undefined) {
      setAnswer({});
      return;
    }
    setProblem(undefined);
    setIsBusy(true);
    try {
      await exchange(isSetup ? { token, name, password } : { token, password });
    } catch (error) {
      await showFailure(error);
      return;
    }
    // A failed read still moves the access of the tab, which the dashboard route then draws.
    await checkAccess().catch(() => undefined);
    // Another link opened meanwhile has its own form, which this answer must not take away.
    if (isShown.current) {
      await navigate("/", { replace: true });
    }
  };

  return (
    <AuthForm
      submitLabel={isSetup ? "Create administrator" : "Set password and sign in"}
      isBusy={isBusy}
      answer={answer}
      onSubmit={() => void handleSubmit()}
    >
      {problem !== undefined && <ErrorBox>{problem}</ErrorBox>}
      <AuthField
        id="name"
        label="Name"
        autoComplete="username"
        value={name}
        onChange={setName}
        error={errors.name}
        isReadOnly={!isSetup}
        maxLength={isSetup ? 254 : undefined}
        hasAutoFocus={isSetup}
      />
      <AuthField
        id="password"
        label={kind === "reset" ? "New password" : "Password"}
        autoComplete="new-password"
        value={password}
        onChange={setPassword}
        error={errors.password}
        hint="15 to 256 characters"
        hasAutoFocus={!isSetup}
      />
    </AuthForm>
  );
}

function DeadSetupText({ route }: { route: SetupRoute }) {
  if (route === "file") {
    return (
      <>
        on the server where Sortie runs, <SetupFileSteps />
      </>
    );
  }
  return route === "stopped"
    ? "stop Sortie and run this command on the server. Then start Sortie and open the link the command printed"
    : "run this command on the server where Sortie runs and open the new link it prints";
}

interface LinkPageProps {
  kind: LinkKind;
  token: string;
}

function LinkPage({ kind, token }: LinkPageProps) {
  const [state, setState] = useState<LinkState>({ name: "checking" });

  useEffect(() => {
    let isCurrent = true;
    void checkLink(kind, token).then((next) => {
      if (!isCurrent) {
        return;
      }
      // Until Sortie has answered for the token, it stays in the address for a reload to try again.
      if (next.name === "form" || next.name === "dead") {
        removeToken();
      }
      setState(next);
    });
    return () => {
      isCurrent = false;
    };
  }, [kind, token]);

  // Every answer draws an access screen, so the wait for it already takes that screen's ground.
  if (state.name === "checking") {
    return <div data-ground="surface" />;
  }

  const documentTitle = kind === "setup" ? "Set up Sortie" : "Set your password - Sortie";
  const signInLink = (
    <Link to="/" className={LINK_STYLES}>
      sign in
    </Link>
  );

  if (state.name === "saved") {
    return (
      <AuthFrame title="Your password is set" documentTitle={documentTitle}>
        <AuthText>Sign in with it to continue.</AuthText>
        <Link to="/" className={buttonStyles("primary", "w-full")}>
          Sign in
        </Link>
      </AuthFrame>
    );
  }

  if (state.name === "dead") {
    const isSetup = kind === "setup";
    return (
      <AuthFrame
        title={isSetup ? "This setup link no longer works" : "This link no longer works"}
        documentTitle={documentTitle}
        isWide={isSetup}
      >
        <div className="flex flex-col gap-sm">
          <AuthText>It was already used, was replaced by a newer one, or has expired.</AuthText>
          {isSetup ? (
            <>
              <AuthText>
                If Sortie already has an administrator, {signInLink}. Otherwise,{" "}
                <DeadSetupText route={state.route} />.
              </AuthText>
              {state.route === "file" ? <SetupAddressCard /> : <SetupCommandCard />}
              <AuthText>If you have no access to the server, ask the person who runs it.</AuthText>
            </>
          ) : (
            <AuthText>
              If you already set your password, {signInLink}. Otherwise, ask your administrator for
              a new link.
            </AuthText>
          )}
        </div>
      </AuthFrame>
    );
  }

  return (
    <AuthFrame title={TITLES[kind]} documentTitle={documentTitle}>
      {state.name === "form" && (
        <LinkForm kind={kind} token={token} userName={state.userName} onEnd={setState} />
      )}
      {state.name === "insecure" && <ErrorBox>{INSECURE_TEXT}</ErrorBox>}
      {state.name === "unchecked" && (
        <>
          <ErrorBox>
            {state.isUnavailable
              ? UNAVAILABLE_TEXT
              : "Sortie did not answer, so the link could not be checked."}
          </ErrorBox>
          <Button className="self-start" onClick={() => window.location.reload()}>
            Try again
          </Button>
        </>
      )}
    </AuthFrame>
  );
}

interface LinkScreenProps {
  kind: LinkKind;
}

/** The page a setup, invite, or reset link opens, where a person sets a password. */
export function LinkScreen({ kind }: LinkScreenProps) {
  const [opened, setOpened] = useState(() => ({ token: readToken(), count: 0 }));

  useEffect(() => {
    const handleHashChange = () => {
      setOpened((previous) => ({ token: readToken(), count: previous.count + 1 }));
    };
    window.addEventListener("hashchange", handleHashChange);
    return () => window.removeEventListener("hashchange", handleHashChange);
  }, []);

  if (opened.token === "") {
    return (
      <AccessGate>
        <Navigate to="/" replace />
      </AccessGate>
    );
  }
  return <LinkPage key={opened.count} kind={kind} token={opened.token} />;
}
