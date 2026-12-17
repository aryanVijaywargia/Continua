import { Component, type ErrorInfo, type ReactNode } from 'react';
import { LoadErrorState } from './PageState';

interface PageErrorBoundaryProps {
  children: ReactNode;
}

interface PageErrorBoundaryState {
  error: Error | null;
}

/**
 * Catches a render error in one page and shows it with a Retry button, so the
 * console frame stays up instead of the whole app unmounting to a blank page
 * (#320). AppShell keys it by path, so moving to another page clears the error.
 */
export class PageErrorBoundary extends Component<PageErrorBoundaryProps, PageErrorBoundaryState> {
  state: PageErrorBoundaryState = { error: null };

  static getDerivedStateFromError(error: Error): PageErrorBoundaryState {
    return { error };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error('The page failed to render', error, info.componentStack);
  }

  render() {
    if (this.state.error) {
      return (
        <LoadErrorState onRetry={() => this.setState({ error: null })}>
          This page failed to render: {this.state.error.message}
        </LoadErrorState>
      );
    }
    return this.props.children;
  }
}
