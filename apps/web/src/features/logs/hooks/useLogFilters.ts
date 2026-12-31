import { useMemo } from 'react';
import { useLocalStorage } from '@/hooks/useLocalStorage';
import type { HttpMethod, ParsedLogLine, StatusGroup } from './logTypes';
import { HTTP_METHODS, STATUS_GROUPS, resolveStatusGroup } from './logTypes';

const VALID_HTTP_METHODS = new Set<string>(HTTP_METHODS);
const VALID_STATUS_GROUPS = new Set<string>(STATUS_GROUPS);
const PATH_FILTER_LIMIT = 12;

interface UseLogFiltersOptions {
  parsedLines: ParsedLogLine[];
}

export interface UseLogFiltersReturn {
  methodFilters: HttpMethod[];
  statusFilters: StatusGroup[];
  pathFilters: string[];
  methodFilterSet: Set<HttpMethod>;
  statusFilterSet: Set<StatusGroup>;
  pathFilterSet: Set<string>;
  hasStructuredFilters: boolean;
  methodCounts: Partial<Record<HttpMethod, number>>;
  statusCounts: Partial<Record<StatusGroup, number>>;
  pathOptions: Array<{ path: string; count: number }>;
  toggleMethodFilter: (method: HttpMethod) => void;
  toggleStatusFilter: (group: StatusGroup) => void;
  togglePathFilter: (path: string) => void;
  clearStructuredFilters: () => void;
}

export function useLogFilters(options: UseLogFiltersOptions): UseLogFiltersReturn {
  const { parsedLines } = options;

  const [storedMethodFilters, setMethodFilters] = useLocalStorage<HttpMethod[]>(
    'logsPage.methodFilters',
    []
  );
  const methodFilters = useMemo(
    () =>
      Array.isArray(storedMethodFilters)
        ? storedMethodFilters.filter(
            (method): method is HttpMethod =>
              typeof method === 'string' && VALID_HTTP_METHODS.has(method)
          )
        : [],
    [storedMethodFilters]
  );
  const [storedStatusFilters, setStatusFilters] = useLocalStorage<StatusGroup[]>(
    'logsPage.statusFilters',
    []
  );
  const statusFilters = useMemo(
    () =>
      Array.isArray(storedStatusFilters)
        ? storedStatusFilters.filter(
            (group): group is StatusGroup =>
              typeof group === 'string' && VALID_STATUS_GROUPS.has(group)
          )
        : [],
    [storedStatusFilters]
  );
  const [storedPathFilters, setPathFilters] = useLocalStorage<string[]>(
    'logsPage.pathFilters',
    []
  );
  const pathFilters = useMemo(
    () =>
      Array.isArray(storedPathFilters)
        ? storedPathFilters.filter((path): path is string => typeof path === 'string')
        : [],
    [storedPathFilters]
  );
  const methodFilterSet = useMemo(() => new Set(methodFilters), [methodFilters]);
  const statusFilterSet = useMemo(() => new Set(statusFilters), [statusFilters]);
  const pathFilterSet = useMemo(() => new Set(pathFilters), [pathFilters]);
  const hasStructuredFilters =
    methodFilters.length > 0 || statusFilters.length > 0 || pathFilters.length > 0;

  const methodCounts = useMemo(() => {
    const counts: Partial<Record<HttpMethod, number>> = {};
    parsedLines.forEach((line) => {
      if (!line.method) return;
      counts[line.method] = (counts[line.method] ?? 0) + 1;
    });
    return counts;
  }, [parsedLines]);

  const statusCounts = useMemo(() => {
    const counts: Partial<Record<StatusGroup, number>> = {};
    parsedLines.forEach((line) => {
      const statusGroup = resolveStatusGroup(line.statusCode);
      if (!statusGroup) return;
      counts[statusGroup] = (counts[statusGroup] ?? 0) + 1;
    });
    return counts;
  }, [parsedLines]);

  const pathOptions = useMemo(() => {
    const counts = new Map<string, number>();
    parsedLines.forEach((line) => {
      if (!line.path) return;
      counts.set(line.path, (counts.get(line.path) ?? 0) + 1);
    });
    const options = Array.from(counts.entries())
      .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
      .slice(0, PATH_FILTER_LIMIT)
      .map(([path, count]) => ({ path, count }));
    // Keep active persisted filters visible (with count 0 when logs rotated) so
    // users can still see and clear them instead of silently losing the preference.
    const optionPaths = new Set(options.map((item) => item.path));
    pathFilters.forEach((path) => {
      if (optionPaths.has(path)) return;
      optionPaths.add(path);
      options.push({ path, count: counts.get(path) ?? 0 });
    });
    return options;
  }, [parsedLines, pathFilters]);

  const toggleMethodFilter = (method: HttpMethod) => {
    setMethodFilters((prev) => {
      const current = Array.isArray(prev)
        ? prev.filter(
            (item): item is HttpMethod => typeof item === 'string' && VALID_HTTP_METHODS.has(item)
          )
        : [];
      return current.includes(method)
        ? current.filter((item) => item !== method)
        : [...current, method];
    });
  };

  const toggleStatusFilter = (group: StatusGroup) => {
    setStatusFilters((prev) => {
      const current = Array.isArray(prev)
        ? prev.filter(
            (item): item is StatusGroup => typeof item === 'string' && VALID_STATUS_GROUPS.has(item)
          )
        : [];
      return current.includes(group)
        ? current.filter((item) => item !== group)
        : [...current, group];
    });
  };
  const togglePathFilter = (path: string) => {
    setPathFilters((prev) => {
      const current = Array.isArray(prev) ? prev : [];
      return current.includes(path)
        ? current.filter((item) => item !== path)
        : [...current, path];
    });
  };

  const clearStructuredFilters = () => {
    setMethodFilters([]);
    setStatusFilters([]);
    setPathFilters([]);
  };

  return {
    methodFilters,
    statusFilters,
    pathFilters,
    methodFilterSet,
    statusFilterSet,
    pathFilterSet,
    hasStructuredFilters,
    methodCounts,
    statusCounts,
    pathOptions,
    toggleMethodFilter,
    toggleStatusFilter,
    togglePathFilter,
    clearStructuredFilters,
  };
}
