import { useEffect, useRef, useState } from 'react';
import {
  Alert,
  Box,
  Button,
  Chip,
  Divider,
  IconButton,
  Menu,
  MenuItem,
  Stack,
  TextField,
  ToggleButton,
  ToggleButtonGroup,
  Tooltip,
  Typography,
} from '@mui/material';
import ContentCopyOutlinedIcon from '@mui/icons-material/ContentCopyOutlined';
import DataObjectOutlinedIcon from '@mui/icons-material/DataObjectOutlined';
import HistoryOutlinedIcon from '@mui/icons-material/HistoryOutlined';
import RestartAltOutlinedIcon from '@mui/icons-material/RestartAltOutlined';
import StopOutlinedIcon from '@mui/icons-material/StopOutlined';
import { runWorkbenchQuery } from 'api/explorer';
import type {
  MongoDocument,
  QueryHistoryEntry,
  WorkbenchQueryMode,
} from 'api/explorer.types';
import { errorText } from 'utils/error-message';
import { CODE_BLOCK_SX, MONOSPACE_SX } from 'components/surface.constants';
import { Messages } from './query-panel.messages';
import { CellDetailDialog, type CellDetail } from './cell-detail-dialog/cell-detail-dialog';
import { ResultsTable } from './results-table/results-table';

type ViewMode = 'table' | 'json';

const DEFAULT_QUERIES: Record<WorkbenchQueryMode, string> = {
  find: JSON.stringify(
    {
      filter: {},
      projection: {},
      sort: { _id: -1 },
      limit: 20,
    },
    null,
    2
  ),
  aggregate: JSON.stringify(
    [
      { $match: {} },
      { $sort: { _id: -1 } },
      { $limit: 20 },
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
const MONOSPACE_INPUT = { input: { sx: { ...MONOSPACE_SX, fontSize: '0.8125rem' } } };

interface QueryPanelProps {
  k8sCluster: string;
  cluster: string;
  namespace: string;
  initialDb: string | null;
  initialCollection: string | null;
}

export const QueryPanel = ({ k8sCluster, cluster, namespace, initialDb, initialCollection }: QueryPanelProps) => {
  const [db, setDb] = useState(initialDb ?? '');
  const [collection, setCollection] = useState(initialCollection ?? '');
  const [mode, setMode] = useState<WorkbenchQueryMode>('find');
  const [queries, setQueries] = useState(DEFAULT_QUERIES);
  const [results, setResults] = useState<MongoDocument[] | null>(null);
  const [durationMs, setDurationMs] = useState<number | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [viewMode, setViewMode] = useState<ViewMode>('table');
  const [cellDetail, setCellDetail] = useState<CellDetail | null>(null);
  const [history, setHistory] = useState<QueryHistoryEntry[]>([]);
  const [historyAnchor, setHistoryAnchor] = useState<HTMLElement | null>(null);
  const [examplesAnchor, setExamplesAnchor] = useState<HTMLElement | null>(null);
  const [copied, setCopied] = useState(false);
  const abortController = useRef<AbortController | null>(null);
  const historyKey = `mongodb-explorer:query-history:${k8sCluster}/${namespace}/${cluster}`;

  useEffect(() => {
    if (initialDb) {
      setDb(initialDb);
      setResults(null);
      setDurationMs(null);
    }
  }, [initialDb]);
  useEffect(() => {
    if (initialCollection) {
      setCollection(initialCollection);
      setResults(null);
      setDurationMs(null);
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

  const validateQuery = () => {
    let parsed: unknown;
    try {
      parsed = JSON.parse(query);
    } catch {
      throw new Error(Messages.invalidQuery);
    }
    if (mode === 'find' && (!parsed || Array.isArray(parsed) || typeof parsed !== 'object')) {
      throw new Error(Messages.findMustBeObject);
    }
    if (mode === 'aggregate' && !Array.isArray(parsed)) {
      throw new Error(Messages.aggregateMustBeArray);
    }
  };

  const handleRun = () => {
    if (!db.trim() || !collection.trim()) {
      setError(Messages.missingTarget);
      return;
    }

    try {
      validateQuery();
    } catch (e: unknown) {
      setError(errorText(e));
      return;
    }

    abortController.current?.abort();
    const controller = new AbortController();
    abortController.current = controller;
    setLoading(true);
    setError(null);
    runWorkbenchQuery(k8sCluster, cluster, namespace, db.trim(), collection.trim(), mode, query, controller.signal)
      .then((result) => {
        setResults(result.documents);
        setDurationMs(result.durationMs);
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
      })
      .catch((e: unknown) => {
        if (controller.signal.aborted) return;
        setError(errorText(e));
        setResults(null);
        setDurationMs(null);
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
        if (abortController.current === controller) abortController.current = null;
      });
  };

  const updateQuery = (value: string) => {
    setQueries((current) => ({ ...current, [mode]: value }));
    setError(null);
  };

  const formatQuery = () => {
    try {
      updateQuery(JSON.stringify(JSON.parse(query), null, 2));
    } catch {
      setError(Messages.invalidQuery);
    }
  };

  const resetQuery = () => {
    updateQuery(DEFAULT_QUERIES[mode]);
    setResults(null);
    setDurationMs(null);
  };

  return (
    <Stack spacing={2}>
      <Box sx={{ display: 'grid', gridTemplateColumns: { xs: '1fr', sm: '1fr 1fr' }, gap: 1.5 }}>
        <TextField
          label={Messages.database}
          size="small"
          value={db}
          placeholder="mydb"
          onChange={(e) => setDb(e.target.value)}
          slotProps={MONOSPACE_INPUT}
        />
        <TextField
          label={Messages.collection}
          size="small"
          value={collection}
          placeholder="users"
          onChange={(e) => setCollection(e.target.value)}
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
            onChange={(_, nextMode: WorkbenchQueryMode | null) => nextMode && setMode(nextMode)}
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
        <TextField
          label={mode === 'find' ? Messages.findEditor : Messages.aggregateEditor}
          fullWidth
          multiline
          minRows={10}
          maxRows={18}
          value={query}
          onChange={(event) => updateQuery(event.target.value)}
          onKeyDown={(event) => {
            if ((event.ctrlKey || event.metaKey) && event.key === 'Enter') {
              event.preventDefault();
              handleRun();
            }
          }}
          slotProps={{
            input: {
              sx: {
                ...MONOSPACE_SX,
                fontSize: '0.8125rem',
                lineHeight: 1.55,
                borderRadius: 0,
              },
            },
          }}
          variant="outlined"
          sx={{
            '& .MuiOutlinedInput-notchedOutline': { border: 0 },
            '& .MuiFormLabel-root': { bgcolor: 'background.paper', px: 0.5 },
          }}
        />
        <Typography
          variant="caption"
          color="text.secondary"
          sx={{ display: 'block', px: 1.5, pb: 1 }}
        >
          {mode === 'find' ? Messages.findHint : Messages.aggregateHint} Press Ctrl/Cmd+Enter to run.
        </Typography>
      </Box>

      {error && <Alert severity="error">{error}</Alert>}

      {results !== null && (
        <Box>
          <Stack direction="row" spacing={1.5} sx={{ alignItems: 'center', mb: 1, flexWrap: 'wrap' }}>
            <Typography variant="body2" color="text.secondary">
              {Messages.documentsReturned(results.length)}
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
            <ResultsTable documents={results} onCellClick={setCellDetail} />
          )}
        </Box>
      )}

      <Menu anchorEl={examplesAnchor} open={examplesAnchor !== null} onClose={() => setExamplesAnchor(null)}>
        {EXAMPLES.map((example) => (
          <MenuItem
            key={example.label}
            onClick={() => {
              setMode(example.mode);
              setQueries((current) => ({ ...current, [example.mode]: example.query }));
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

      <CellDetailDialog detail={cellDetail} onClose={() => setCellDetail(null)} />
    </Stack>
  );
};
