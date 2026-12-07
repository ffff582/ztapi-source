import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useState,
  type PropsWithChildren,
  type ReactNode,
} from 'react';
import { Navigate, useLocation } from 'react-router-dom';
import {
  getAuthSession,
  getAuthSessionExpiryMs,
  login as loginRequest,
  logoutSession,
  refreshSession,
  register as registerRequest,
  subscribeAuthSession,
} from '../api/client';
import type { AuthCredentials, AuthUser } from '../api/contracts';
import { useLocale } from '../i18n/locale';
import { consoleReturnTo } from '../features/auth/return-to';

type AuthState =
  | { status: 'loading'; user: null }
  | { status: 'unauthenticated'; user: null }
  | { status: 'authenticated'; user: AuthUser };

type AuthContextValue = AuthState & {
  login: (credentials: AuthCredentials) => Promise<void>;
  register: (credentials: AuthCredentials) => Promise<void>;
  logout: () => Promise<void>;
};

const AuthContext = createContext<AuthContextValue | null>(null);

const PROACTIVE_REFRESH_LEAD_MS = 120_000;
const MIN_PROACTIVE_REFRESH_DELAY_MS = 30_000;

export function AuthProvider({ children }: PropsWithChildren) {
  const [state, setState] = useState<AuthState>({
    status: 'loading',
    user: null,
  });

  useEffect(() => {
    let active = true;
    let refreshTimer: ReturnType<typeof setTimeout> | undefined;

    const clearRefreshTimer = () => {
      if (refreshTimer !== undefined) {
        clearTimeout(refreshTimer);
        refreshTimer = undefined;
      }
    };

    const scheduleProactiveRefresh = () => {
      clearRefreshTimer();
      const expiryMs = getAuthSessionExpiryMs();
      if (!active || expiryMs === null || getAuthSession() === null) {
        return;
      }
      const delay = Math.max(
        MIN_PROACTIVE_REFRESH_DELAY_MS,
        expiryMs - Date.now() - PROACTIVE_REFRESH_LEAD_MS,
      );
      refreshTimer = setTimeout(() => {
        if (!active || getAuthSession() === null) {
          return;
        }
        void refreshSession().catch(() => {
          // Transient network failures keep the remaining in-memory token and retry before expiry.
          if (active && getAuthSession() !== null) {
            scheduleProactiveRefresh();
          }
        });
      }, delay);
    };

    const handleVisibilityChange = () => {
      if (!active || document.visibilityState !== 'visible' || getAuthSession() === null) {
        return;
      }
      const expiryMs = getAuthSessionExpiryMs();
      if (expiryMs !== null && Date.now() >= expiryMs - PROACTIVE_REFRESH_LEAD_MS) {
        void refreshSession().catch(() => {});
      }
    };

    document.addEventListener('visibilitychange', handleVisibilityChange);

    const unsubscribe = subscribeAuthSession((user) => {
      if (!active) {
        return;
      }

      if (user === null) {
        clearRefreshTimer();
        setState({ status: 'unauthenticated', user: null });
      } else {
        setState({ status: 'authenticated', user });
        scheduleProactiveRefresh();
      }
    });

    void refreshSession().catch(() => {
      if (active) {
        setState({ status: 'unauthenticated', user: null });
      }
    });

    return () => {
      active = false;
      clearRefreshTimer();
      document.removeEventListener('visibilitychange', handleVisibilityChange);
      unsubscribe();
    };
  }, []);

  const value = useMemo<AuthContextValue>(
    () => ({
      ...state,
      login: async (credentials) => {
        await loginRequest(credentials);
      },
      register: async (credentials) => {
        await registerRequest(credentials);
      },
      logout: logoutSession,
    }),
    [state],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth() {
  const context = useContext(AuthContext);

  if (context === null) {
    throw new Error('useAuth must be used within AuthProvider.');
  }

  return context;
}

function SessionLoading() {
  const { t } = useLocale();
  return (
    <main className="session-loading" aria-live="polite" aria-busy="true">
      <img src="/brand/ztapi-mark.png" alt="" width="24" height="24" />
      <span>{t('正在确认会话...')}</span>
    </main>
  );
}

export function ProtectedRoute({ children }: { children: ReactNode }) {
  const { status } = useAuth();
  const location = useLocation();

  if (status === 'loading') {
    return <SessionLoading />;
  }

  if (status === 'unauthenticated') {
    return <Navigate to={`/login?redirect=${encodeURIComponent(`${location.pathname}${location.search}${location.hash}`)}`} replace />;
  }

  return children;
}

export function PublicOnlyRoute({ children }: { children: ReactNode }) {
  const { status } = useAuth();
  const location = useLocation();

  if (status === 'loading') {
    return <SessionLoading />;
  }

  if (status === 'authenticated') {
    return <Navigate to={consoleReturnTo(location.search)} replace />;
  }

  return children;
}
