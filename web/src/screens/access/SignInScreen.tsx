import { useState } from "react";

import { ApiError, signIn } from "@/api/client";
import { checkAccess } from "@/api/queries";

import { AuthField, AuthForm, AuthFrame, ErrorBox, problemText } from "./AuthFrame";

import type { FormAnswer } from "./AuthFrame";
import type { Access } from "@/api/access";

const REFUSED_TEXT =
  "Check the name and the password. After several failures Sortie refuses every try for up to 5 minutes. An administrator can issue a reset link.";

interface SignInScreenProps {
  access: Extract<Access, { kind: "sign-in" }>;
}

/** Asks for a name and a password. */
export function SignInScreen({ access }: SignInScreenProps) {
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [errors, setErrors] = useState<{
    name?: string | undefined;
    password?: string | undefined;
  }>({});
  // `undefined` leaves the box to the access of the tab, which words a refused state read.
  const [problem, setProblem] = useState<string | null>();
  const [isBusy, setIsBusy] = useState(false);
  const [answer, setAnswer] = useState<FormAnswer>();
  const shownProblem = problem === undefined ? access.message : problem;

  const showAnswer = (text: string | undefined, field?: "password") => {
    setProblem(text);
    setIsBusy(false);
    setAnswer(field === undefined ? {} : { field });
  };

  const handleSubmit = async () => {
    const found = {
      name: name === "" ? "Enter a name." : undefined,
      password: password === "" ? "Enter a password." : undefined,
    };
    setErrors(found);
    if (found.name !== undefined || found.password !== undefined) {
      setAnswer({});
      return;
    }
    setProblem(null);
    setIsBusy(true);
    try {
      await signIn(name, password);
    } catch (error) {
      if (error instanceof ApiError && error.status === 401 && error.code === "sign_in_refused") {
        setPassword("");
        showAnswer(REFUSED_TEXT, "password");
      } else {
        showAnswer(problemText(error));
      }
      return;
    }
    try {
      await checkAccess();
      showAnswer(undefined);
    } catch (error) {
      const isWordedByAccess =
        error instanceof ApiError && error.status === 403 && error.code !== null;
      showAnswer(isWordedByAccess ? undefined : problemText(error));
    }
  };

  return (
    <AuthFrame title="Sign in" documentTitle="Sign in - Sortie">
      <AuthForm
        submitLabel={isBusy ? "Signing in" : "Sign in"}
        isBusy={isBusy}
        answer={answer}
        onSubmit={() => void handleSubmit()}
      >
        {access.hasEnded && !isBusy && shownProblem === null && (
          <p
            role="status"
            className="rounded-xl border border-line bg-surface p-md text-body-md text-ink-body"
          >
            Your session ended.
          </p>
        )}
        {shownProblem !== null && <ErrorBox>{shownProblem}</ErrorBox>}
        <AuthField
          id="name"
          label="Name"
          autoComplete="username"
          value={name}
          onChange={setName}
          error={errors.name}
          maxLength={254}
          hasAutoFocus
        />
        <AuthField
          id="password"
          label="Password"
          autoComplete="current-password"
          value={password}
          onChange={setPassword}
          error={errors.password}
        />
      </AuthForm>
    </AuthFrame>
  );
}
