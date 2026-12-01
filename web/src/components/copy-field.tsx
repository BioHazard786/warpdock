import type { ReactNode } from "react";

import {
  CodeBlock,
  CodeBlockActions,
  CodeBlockContent,
  CodeBlockCopyButton,
  CodeBlockHeader,
  CodeBlockLine,
  CodeBlockTitle,
} from "@/components/ui/code-block";

/** Plain copyable text in warpdrop's CliBox style; a title adds a header with the copy button in it. */
export const CopyField = ({
  children,
  className,
  prompt = false,
  title,
  value,
}: {
  /** Replaces the shown text; `value` is still what gets copied. */
  children?: ReactNode;
  className?: string;
  /** Show the leading `$` of a shell command. */
  prompt?: boolean;
  title?: string;
  value: string;
}) => {
  const copy = (
    <CodeBlockActions className="opacity-100!">
      <CodeBlockCopyButton value={value} />
    </CodeBlockActions>
  );
  return (
    <CodeBlock className={className} size="sm">
      {title ? (
        <CodeBlockHeader>
          <CodeBlockTitle>{title}</CodeBlockTitle>
          {copy}
        </CodeBlockHeader>
      ) : null}
      <CodeBlockContent className="no-scrollbar! max-h-80">
        {children ??
          value.split("\n").map((line, i) => (
            // Lines have no identity beyond their position.
            // oxlint-disable-next-line react/no-array-index-key
            <CodeBlockLine key={i}>
              {prompt ? (
                <span className="text-muted-foreground select-none">$ </span>
              ) : null}
              {line}
            </CodeBlockLine>
          ))}
      </CodeBlockContent>
      {title ? null : copy}
    </CodeBlock>
  );
};
