import { authClient } from "@/lib/auth-client";

export default function BetterAuthHeader() {
  const { data: session, isPending } = authClient.useSession();

  if (isPending) {
    return <div className="bg-muted h-8 w-8 animate-pulse" />;
  }

  if (session?.user) {
    return (
      <div className="flex items-center gap-2">
        {session.user.image ? (
          <img src={session.user.image} alt="" className="h-8 w-8" />
        ) : (
          <div className="bg-muted flex h-8 w-8 items-center justify-center">
            <span className="text-muted-foreground text-xs font-medium">
              {session.user.name?.charAt(0).toUpperCase() || "U"}
            </span>
          </div>
        )}
        <button
          type="button"
          onClick={() => {
            void authClient.signOut();
          }}
          className="bg-background text-foreground hover:bg-muted h-9 flex-1 border px-4 text-sm font-medium transition-colors"
        >
          Sign out
        </button>
      </div>
    );
  }

  return null;
}
