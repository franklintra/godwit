import type { Approval } from "@/mygo";

// The questions of an approval, apart from the panel that shows them: the compose page reads a
// form's round without loading the Wit panel (ComposePage loads it on demand).

export type Question = {
  question: string;
  header: string;
  /** Shown under the question, when the model gives one. */
  description?: string;
  multiSelect: boolean;
  options: { label: string; description: string }[];
  /**
   * An MCP form's field: choice (options only), text, number, integer or boolean (yes or no);
   * none for Wit's questions (options and the user's own words).
   */
  kind?: string;
  required?: boolean;
};

export type Questions = {
  questions: Question[];
  answers?: string[][];
  /** For an MCP server's form: the server that asks, the round (from 1), and what it says. */
  server?: string;
  round?: number;
  message?: string;
};

/** A question's arguments (an MCP form's, else the call's), with its answers once answered; no questions when they do not parse. */
export function questionArgs(a: Approval): Questions {
  try {
    const v = JSON.parse(a.form || a.args || "{}");
    if (Array.isArray(v?.questions)) return v;
  } catch {
    // not JSON: no questions to show
  }
  return { questions: [] };
}

/** The round of a's form the user answers (0: ask_user_question's, which has no rounds). */
export const formRound = (a: Approval) => questionArgs(a).round ?? 0;
