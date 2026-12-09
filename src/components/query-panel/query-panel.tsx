import { useEffect, useRef, useState } from 'react';
import {
  Alert,
  Box,
  Button,
  Checkbox,
  Chip,
  Divider,
  IconButton,
  ListItemIcon,
  ListItemText,
  Menu,
  MenuItem,
  Select,
  Stack,
  TextField,
  ToggleButton,
  ToggleButtonGroup,
  Tooltip,
  Typography,
} from '@mui/material';
import ContentCopyOutlinedIcon from '@mui/icons-material/ContentCopyOutlined';
import DataObjectOutlinedIcon from '@mui/icons-material/DataObjectOutlined';
import DownloadOutlinedIcon from '@mui/icons-material/DownloadOutlined';
import HistoryOutlinedIcon from '@mui/icons-material/HistoryOutlined';
import KeyboardArrowLeftOutlinedIcon from '@mui/icons-material/KeyboardArrowLeftOutlined';
import KeyboardArrowRightOutlinedIcon from '@mui/icons-material/KeyboardArrowRightOutlined';
import RestartAltOutlinedIcon from '@mui/icons-material/RestartAltOutlined';
import StopOutlinedIcon from '@mui/icons-material/StopOutlined';
import TerminalOutlinedIcon from '@mui/icons-material/TerminalOutlined';
import ViewColumnOutlinedIcon from '@mui/icons-material/ViewColumnOutlined';
import { runWorkbenchQuery } from 'api/explorer';
import type {
  MongoDocument,
  QueryHistoryEntry,
  WorkbenchQueryMode,
} from 'api/explorer.types';
import { errorText } from 'utils/error-message';
import { CODE_BLOCK_SX, MONOSPACE_SX } from 'components/surface.constants';
import { QueryEditor } from 'components/query-editor/query-editor';
import { formatQuerySource, validateQuerySource } from 'components/query-editor/query-editor.utils';
import { Messages } from './query-panel.messages';
import { CellDetailDialog, type CellDetail } from './cell-detail-dialog/cell-detail-dialog';
import {
  mongoshSnippet,
  resultColumns,
  serializeResultsCsv,
  serializeResultsJsonLines,
} from './query-panel.utils';
import { ResultsTable } from './results-table/results-table';

type ViewMode = 'table' | 'json';

const DEFAULT_QUERIES: Record<WorkbenchQueryMode, string> = {
  find: JSON.stringify(
    {
      filter: {},
      projection: {},
      sort: { _id: -1 },
    },
    null,
    2
  ),
  aggregate: JSON.stringify(
    [
      { $match: {} },
      { $sort: { _id: -1 } },
    ],
    null,
    2
  ),
};
const EXAMPLES: Array<{
  label: string;
  mode: WorkbenchQueryMode;
  query: string;
}> = [
  {
    label: Messages.latestDocuments,
    mode: 'find',
    query: DEFAULT_QUERIES.find,
  },
  {
    label: Messages.objectIdLookup,
    mode: 'find',
    query: JSON.stringify(
      {
        filter: { _id: { $oid: '507f1f77bcf86cd799439011' } },
        limit: 1,
      },
      null,
      2
    ),
  },
  {
    label: Messages.groupByField,
    mode: 'aggregate',
    query: JSON.stringify(
      [
        { $group: { _id: '$status', count: { $sum: 1 } } },
        { $sort: { count: -1 } },
      ],
      null,
      2
    ),
  },
];
const MAX_HISTORY = 12;
const PAGE_SIZES = [10, 20, 50, 100];
const MONOSPACE_INPUT = { input: { sx: { ...MONOSPACE_SX, fontSize: '0.8125rem' } } };

interface QueryPanelProps {
  k8sCluster: string;
  cluster: string;
  namespace: string;
  initialDb: string | null;
  initialCollection: string | null;
}

function downloadText(contents: string, filename: string, type: string) {
  const url = URL.createObjectURL(new Blob([contents], { type }));
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  link.click();
  URL.revokeObjectURL(url);
}

export const QueryPanel = ({ k8sCluster, cluster, namespace, initialDb, initialCollection }: QueryPanelProps) => {
  const [db, setDb] = useState(initialDb ?? '');
  const [collection, setCollection] = useState(initialCollection ?? '');
  const [mode, setMode] = useState<WorkbenchQueryMode>('find');
  const [queries, setQueries] = useState(DEFAULT_QUERIES);
  const [results, setResults] = useState<MongoDocument[] | null>(null);
  const [durationMs, setDurationMs] = useState<number | null>(null);
  const [page, setPage] = useState(0);
  const [pageSize, setPageSize] = useState(20);
  const [hasMore, setHasMore] = useState(false);
  const [visibleColumns, setVisibleColumns] = useState<string[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [viewMode, setViewMode] = useState<ViewMode>('table');
  const [cellDetail, setCellDetail] = useState<CellDetail | null>(null);
  const [history, setHistory] = useState<QueryHistoryEntry[]>([]);
  const [historyAnchor, setHistoryAnchor] = useState<HTMLElement | null>(null);
  const [examplesAnchor, setExamplesAnchor] = useState<HTMLElement | null>(null);
  const [columnsAnchor, setColumnsAnchor] = useState<HTMLElement | null>(null);
  const [exportAnchor, setExportAnchor] = useState<HTMLElement | null>(null);
  const [copied, setCopied] = useState(false);
  const [mongoshCopied, setMongoshCopied] = useState(false);
  const [lastExecution, setLastExecution] = useState<{
    db: string;
    collection: string;
    mode: WorkbenchQueryMode;
    query: string;
  } | null>(null);
  const abortController = useRef<AbortController | null>(null);
  const historyKey = `mongodb-explorer:query-history:${k8sCluster}/${namespace}/${cluster}`;

  useEffect(() => {
    if (initialDb) {
      setDb(initialDb);
      setResults(null);
      setDurationMs(null);
      setPage(0);
    }
  }, [initialDb]);
  useEffect(() => {
    if (initialCollection) {
      setCollection(initialCollection);
      setResults(null);
      setDurationMs(null);
      setPage(0);
    }
  }, [initialCollection]);
  useEffect(() => {
    try {
      const stored = JSON.parse(localStorage.getItem(historyKey) ?? '[]');
      setHistory(Array.isArray(stored) ? stored.slice(0, MAX_HISTORY) : []);
    } catch {
      setHistory([]);
    }
  }, [historyKey]);
  useEffect(() => () => abortController.current?.abort(), []);

  const query = queries[mode];

  const clearResults = () => {
    setResults(null);
    setDurationMs(null);
    setPage(0);
    setHasMore(false);
  };

  const executeQuery = (targetPage: number, targetPageSize: number, remember: boolean) => {
    if (!db.trim() || !collection.trim()) {
      setError(Messages.missingTarget);
      return;
    }

    const validationError = validateQuerySource(mode, query);
    if (validationError) {
      setError(validationError);
      clearResults();
      return;
    }

    abortController.current?.abort();
    const controller = new AbortController();
    abortController.current = controller;
    setLoading(true);
    setError(null);
    runWorkbenchQuery(
      k8sCluster,
      cluster,
      namespace,
      db.trim(),
      collection.trim(),
      mode,
      query,
      targetPage,
      targetPageSize,
      controller.signal
    )
      .then((result) => {
        setResults(result.documents);
        setDurationMs(result.durationMs);
        setPage(result.page);
        setPageSize(result.pageSize);
        setHasMore(result.hasMore);
        setVisibleColumns(resultColumns(result.documents));
        setLastExecution({
          db: db.trim(),
          collection: collection.trim(),
          mode,
          query,
        });
        if (remember) {
          const entry: QueryHistoryEntry = {
            id: `${Date.now()}-${Math.random().toString(16).slice(2)}`,
            db: db.trim(),
            collection: collection.trim(),
            mode,
            query,
            runAt: new Date().toISOString(),
          };
          setHistory((current) => {
            const next = [
              entry,
              ...current.filter(
                (item) =>
                  item.mode !== entry.mode ||
                  item.query !== entry.query ||
                  item.db !== entry.db ||
                  item.collection !== entry.collection
              ),
            ].slice(0, MAX_HISTORY);
            localStorage.setItem(historyKey, JSON.stringify(next));
            return next;
          });
        }
      })
      .catch((e: unknown) => {
        if (controller.signal.aborted) return;
        setError(errorText(e));
        clearResults();
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
        if (abortController.current === controller) abortController.current = null;
      });
  };

  const handleRun = () => executeQuery(0, pageSize, true);

  const updateQuery = (value: string) => {
    setQueries((current) => ({ ...current, [mode]: value }));
    setError(null);
    clearResults();
  };

  const formatQuery = () => {
    try {
      updateQuery(formatQuerySource(query));
    } catch {
      setError(Messages.invalidQuery);
    }
  };

  const resetQuery = () => {
    updateQuery(DEFAULT_QUERIES[mode]);
  };

  const resultRange = results?.length ? `${page * pageSize + 1}–${page * pageSize + results.length}` : '0';
  const exportFilename = `${db || 'database'}-${collection || 'collection'}-page-${page + 1}`.replace(
    /[^a-zA-Z0-9_.-]/g,
    '-'
  );

  return (
    <Stack spacing={2}>
      <Box sx={{ display: 'grid', gridTemplateColumns: { xs: '1fr', sm: '1fr 1fr' }, gap: 1.5 }}>
        <TextField
          label={Messages.database}
          size="small"
          value={db}
          placeholder="mydb"
          onChange={(e) => {
            setDb(e.target.value);
            clearResults();
          }}
          slotProps={MONOSPACE_INPUT}
        />
        <TextField
          label={Messages.collection}
          size="small"
          value={collection}
          placeholder="users"
          onChange={(e) => {
            setCollection(e.target.value);
            clearResults();
          }}
          slotProps={MONOSPACE_INPUT}
        />
      </Box>

      <Box sx={{ border: 1, borderColor: 'divider', borderRadius: 1, overflow: 'hidden' }}>
        <Stack
          direction="row"
          spacing={1}
          sx={{ alignItems: 'center', p: 1, bgcolor: 'action.hover', flexWrap: 'wrap' }}
        >
          <ToggleButtonGroup
            size="small"
            exclusive
            value={mode}
            onChange={(_, nextMode: WorkbenchQueryMode | null) => {
              if (nextMode) {
                setMode(nextMode);
                clearResults();
              }
            }}
          >
            <ToggleButton value="find">{Messages.find}</ToggleButton>
            <ToggleButton value="aggregate">{Messages.aggregate}</ToggleButton>
          </ToggleButtonGroup>
          <Chip size="small" variant="outlined" label={Messages.readOnly} />
          <Divider orientation="vertical" flexItem sx={{ mx: 0.5 }} />
          <Button
            size="small"
            startIcon={<DataObjectOutlinedIcon />}
            onClick={(event) => setExamplesAnchor(event.currentTarget)}
          >
            {Messages.examples}
          </Button>
          <Button
            size="small"
            startIcon={<HistoryOutlinedIcon />}
            onClick={(event) => setHistoryAnchor(event.currentTarget)}
          >
            {Messages.recent}
          </Button>
          <Box sx={{ flex: 1 }} />
          <Tooltip title={Messages.format}>
            <IconButton size="small" onClick={formatQuery} aria-label={Messages.format}>
              <DataObjectOutlinedIcon fontSize="small" />
            </IconButton>
          </Tooltip>
          <Tooltip title="Reset query">
            <IconButton size="small" onClick={resetQuery} aria-label="Reset query">
              <RestartAltOutlinedIcon fontSize="small" />
            </IconButton>
          </Tooltip>
          <Button
            size="small"
            variant="contained"
            color={loading ? 'inherit' : 'primary'}
            startIcon={loading ? <StopOutlinedIcon /> : undefined}
            onClick={() => {
              if (loading) {
                abortController.current?.abort();
                setLoading(false);
              } else {
                handleRun();
              }
            }}
          >
            {loading ? Messages.cancel : Messages.run}
          </Button>
        </Stack>
        <QueryEditor
          label={mode === 'find' ? Messages.findEditor : Messages.aggregateEditor}
          mode={mode}
          value={query}
          onChange={updateQuery}
          onRun={handleRun}
        />
        <Typography
          variant="caption"
          color="text.secondary"
          sx={{ display: 'block', px: 1.5, pb: 1 }}
        >
          {mode === 'find' ? Messages.findHint : Messages.aggregateHint} Press Ctrl/Cmd+Enter to run; use
          Ctrl+Space for MongoDB operator completion.
        </Typography>
      </Box>

      {error && <Alert severity="error">{error}</Alert>}

      {results !== null && (
        <Box>
          <Stack direction="row" spacing={1.5} sx={{ alignItems: 'center', mb: 1, flexWrap: 'wrap' }}>
            <Typography variant="body2" color="text.secondary">
              {Messages.resultRange(resultRange)}
            </Typography>
            {durationMs !== null && <Chip size="small" label={Messages.duration(durationMs)} />}
            <ToggleButtonGroup
              size="small"
              exclusive
              value={viewMode}
              onChange={(_, mode: ViewMode | null) => mode && setViewMode(mode)}
            >
              <ToggleButton value="table">{Messages.table}</ToggleButton>
              <ToggleButton value="json">{Messages.json}</ToggleButton>
            </ToggleButtonGroup>
            <Box sx={{ flex: 1 }} />
            {viewMode === 'table' && results.length > 0 && (
              <Button
                size="small"
                startIcon={<ViewColumnOutlinedIcon />}
                onClick={(event) => setColumnsAnchor(event.currentTarget)}
              >
                {Messages.columns}
              </Button>
            )}
            <Button
              size="small"
              startIcon={<ContentCopyOutlinedIcon />}
              onClick={async () => {
                try {
                  await navigator.clipboard.writeText(JSON.stringify(results, null, 2));
                  setCopied(true);
                  window.setTimeout(() => setCopied(false), 1500);
                } catch {
                  setError(Messages.copyFailed);
                }
              }}
            >
              {copied ? Messages.copied : Messages.copyResults}
            </Button>
            <Button
              size="small"
              startIcon={<DownloadOutlinedIcon />}
              onClick={(event) => setExportAnchor(event.currentTarget)}
            >
              {Messages.export}
            </Button>
            <Tooltip title={Messages.copyAsMongosh}>
              <IconButton
                size="small"
                onClick={async () => {
                  if (!lastExecution) return;
                  try {
                    await navigator.clipboard.writeText(
                      mongoshSnippet(
                        lastExecution.db,
                        lastExecution.collection,
                        lastExecution.mode,
                        lastExecution.query
                      )
                    );
                    setMongoshCopied(true);
                    window.setTimeout(() => setMongoshCopied(false), 1500);
                  } catch {
                    setError(Messages.copyFailed);
                  }
                }}
                aria-label={mongoshCopied ? Messages.copied : Messages.copyAsMongosh}
              >
                <TerminalOutlinedIcon fontSize="small" />
              </IconButton>
            </Tooltip>
          </Stack>
          {viewMode === 'json' ? (
            <Box component="pre" sx={{ ...CODE_BLOCK_SX, maxHeight: 420 }}>
              {JSON.stringify(results, null, 2)}
            </Box>
          ) : results.length === 0 ? (
            <Typography variant="body2" color="text.secondary">
              {Messages.noDocuments}
            </Typography>
          ) : (
            <ResultsTable documents={results} columns={visibleColumns} onCellClick={setCellDetail} />
          )}
          <Stack direction="row" spacing={1.5} sx={{ alignItems: 'center', justifyContent: 'flex-end', mt: 1 }}>
            <Typography variant="caption" color="text.secondary">
              {Messages.page(page + 1)}
            </Typography>
            <Select
              size="small"
              value={pageSize}
              disabled={loading}
              onChange={(event) => {
                const nextPageSize = Number(event.target.value);
                setPageSize(nextPageSize);
                executeQuery(0, nextPageSize, false);
              }}
              aria-label={Messages.pageSize}
            >
              {PAGE_SIZES.map((size) => (
                <MenuItem key={size} value={size}>
                  {size}
                </MenuItem>
              ))}
            </Select>
            <Button
              size="small"
              startIcon={<KeyboardArrowLeftOutlinedIcon />}
              disabled={loading || page === 0}
              onClick={() => executeQuery(page - 1, pageSize, false)}
            >
              {Messages.previous}
            </Button>
            <Button
              size="small"
              endIcon={<KeyboardArrowRightOutlinedIcon />}
              disabled={loading || !hasMore}
              onClick={() => executeQuery(page + 1, pageSize, false)}
            >
              {Messages.next}
            </Button>
          </Stack>
        </Box>
      )}

      <Menu anchorEl={examplesAnchor} open={examplesAnchor !== null} onClose={() => setExamplesAnchor(null)}>
        {EXAMPLES.map((example) => (
          <MenuItem
            key={example.label}
            onClick={() => {
              setMode(example.mode);
              setQueries((current) => ({ ...current, [example.mode]: example.query }));
              clearResults();
              setExamplesAnchor(null);
            }}
          >
            {example.label}
          </MenuItem>
        ))}
      </Menu>
      <Menu anchorEl={historyAnchor} open={historyAnchor !== null} onClose={() => setHistoryAnchor(null)}>
        {history.length === 0 ? (
          <MenuItem disabled>{Messages.noRecent}</MenuItem>
        ) : (
          history.map((entry) => (
            <MenuItem
              key={entry.id}
              onClick={() => {
                setDb(entry.db);
                setCollection(entry.collection);
                setMode(entry.mode);
                setQueries((current) => ({ ...current, [entry.mode]: entry.query }));
                clearResults();
                setHistoryAnchor(null);
              }}
              sx={{ maxWidth: 520 }}
            >
              <Stack spacing={0.25} sx={{ minWidth: 0 }}>
                <Typography variant="body2" sx={{ fontWeight: 600 }}>
                  {entry.db}.{entry.collection}
                </Typography>
                <Typography variant="caption" color="text.secondary" noWrap sx={MONOSPACE_SX}>
                  {entry.mode}: {entry.query.replace(/\s+/g, ' ').slice(0, 100)}
                </Typography>
              </Stack>
            </MenuItem>
          ))
        )}
      </Menu>
      <Menu anchorEl={columnsAnchor} open={columnsAnchor !== null} onClose={() => setColumnsAnchor(null)}>
        {resultColumns(results ?? []).map((column) => {
          const visible = visibleColumns.includes(column);
          return (
            <MenuItem
              key={column}
              onClick={() =>
                setVisibleColumns((current) =>
                  visible
                    ? current.length === 1
                      ? current
                      : current.filter((item) => item !== column)
                    : [...current, column]
                )
              }
            >
              <ListItemIcon>
                <Checkbox checked={visible} size="small" disableRipple />
              </ListItemIcon>
              <ListItemText primary={column} primaryTypographyProps={{ fontFamily: 'monospace' }} />
            </MenuItem>
          );
        })}
      </Menu>
      <Menu anchorEl={exportAnchor} open={exportAnchor !== null} onClose={() => setExportAnchor(null)}>
        <MenuItem
          onClick={() => {
            downloadText(JSON.stringify(results ?? [], null, 2), `${exportFilename}.json`, 'application/json');
            setExportAnchor(null);
          }}
        >
          JSON
        </MenuItem>
        <MenuItem
          onClick={() => {
            downloadText(
              serializeResultsJsonLines(results ?? []),
              `${exportFilename}.jsonl`,
              'application/x-ndjson'
            );
            setExportAnchor(null);
          }}
        >
          JSONL
        </MenuItem>
        <MenuItem
          onClick={() => {
            const columns = resultColumns(results ?? []);
            downloadText(
              serializeResultsCsv(results ?? [], columns),
              `${exportFilename}.csv`,
              'text/csv;charset=utf-8'
            );
            setExportAnchor(null);
          }}
        >
          CSV
        </MenuItem>
      </Menu>

      <CellDetailDialog detail={cellDetail} onClose={() => setCellDetail(null)} />
    </Stack>
  );
};
