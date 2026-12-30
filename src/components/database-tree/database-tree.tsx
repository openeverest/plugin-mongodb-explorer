import { useEffect, useRef, useState } from 'react';
import {
  Alert,
  Button,
  CircularProgress,
  Collapse,
  List,
  ListItemButton,
  ListItemIcon,
  ListItemText,
  Typography,
} from '@mui/material';
import ExpandMoreIcon from '@mui/icons-material/ExpandMore';
import ChevronRightIcon from '@mui/icons-material/ChevronRight';
import RefreshIcon from '@mui/icons-material/Refresh';
import StorageOutlinedIcon from '@mui/icons-material/StorageOutlined';
import TableChartOutlinedIcon from '@mui/icons-material/TableChartOutlined';
import { fetchCollections, fetchDatabases } from 'api/explorer';
import { errorText } from 'utils/error-message';
import { MONOSPACE_SX } from 'components/surface.constants';
import { Messages } from './database-tree.messages';

export interface CollectionRef {
  db: string;
  collection: string;
}

interface DatabaseTreeProps {
  k8sCluster: string;
  cluster: string;
  namespace: string;
  selected: CollectionRef | null;
  onSelectCollection: (selection: CollectionRef) => void;
}

interface CollectionsState {
  loading?: boolean;
  names?: string[];
  error?: string;
}

const ICON_SX = { minWidth: 28 };

export const DatabaseTree = ({ k8sCluster, cluster, namespace, selected, onSelectCollection }: DatabaseTreeProps) => {
  const [databases, setDatabases] = useState<string[]>([]);
  const [expanded, setExpanded] = useState<Set<string>>(new Set());
  const [collections, setCollections] = useState<Record<string, CollectionsState>>({});
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  // Bumped by every reload, so that late answers to older requests are ignored.
  const generation = useRef(0);

  const loadCollections = (db: string) => {
    const current = generation.current;
    const update = (state: CollectionsState) => {
      if (current === generation.current) setCollections((prev) => ({ ...prev, [db]: state }));
    };
    update({ loading: true });
    fetchCollections(k8sCluster, cluster, namespace, db)
      .then((names) => update({ names }))
      .catch((e: unknown) => update({ error: errorText(e) }));
  };

  const loadDatabases = () => {
    const current = ++generation.current;
    setLoading(true);
    setError(null);
    setCollections({});
    fetchDatabases(k8sCluster, cluster, namespace)
      .then((names) => {
        if (current !== generation.current) return;
        setDatabases(names);
        names.filter((db) => expanded.has(db)).forEach(loadCollections);
      })
      .catch((e: unknown) => current === generation.current && setError(errorText(e)))
      .finally(() => current === generation.current && setLoading(false));
  };

  useEffect(() => {
    loadDatabases();
    return () => {
      generation.current++;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [k8sCluster, cluster, namespace]);

  const toggleDb = (db: string) => {
    const next = new Set(expanded);
    if (next.has(db)) {
      next.delete(db);
    } else {
      next.add(db);
      const state = collections[db];
      if (!state || state.error) loadCollections(db);
    }
    setExpanded(next);
  };

  const retryButton = (onClick: () => void) => (
    <Button color="inherit" size="small" onClick={onClick}>
      {Messages.retry}
    </Button>
  );
  const refreshButton = (
    <Button size="small" startIcon={<RefreshIcon />} onClick={loadDatabases}>
      {Messages.refresh}
    </Button>
  );

  if (loading) {
    return <CircularProgress size={20} sx={{ m: 1 }} aria-label={Messages.loadingDatabases} />;
  }
  if (error) {
    return (
      <Alert severity="error" action={retryButton(loadDatabases)}>
        {error}
      </Alert>
    );
  }
  if (databases.length === 0) {
    return (
      <>
        {refreshButton}
        <Typography variant="body2" color="text.secondary" sx={{ px: 1 }}>
          {Messages.noDatabases}
        </Typography>
      </>
    );
  }

  return (
    <>
      {refreshButton}
      <List dense disablePadding>
        {databases.map((db) => {
          const isOpen = expanded.has(db);
          const state = collections[db];
          const cols = state?.names ?? [];
          return (
            <li key={db}>
              <ListItemButton onClick={() => toggleDb(db)} sx={{ px: 1, borderRadius: 1 }}>
                <ListItemIcon sx={ICON_SX}>
                  {isOpen ? <ExpandMoreIcon fontSize="small" /> : <ChevronRightIcon fontSize="small" />}
                </ListItemIcon>
                <ListItemIcon sx={ICON_SX}>
                  <StorageOutlinedIcon fontSize="small" />
                </ListItemIcon>
                <ListItemText
                  primary={db}
                  slotProps={{ primary: { variant: 'body2', noWrap: true, sx: { ...MONOSPACE_SX, fontWeight: 600 } } }}
                />
              </ListItemButton>
              <Collapse in={isOpen} unmountOnExit>
                {state?.loading ? (
                  <CircularProgress size={16} sx={{ ml: 5, my: 0.5 }} aria-label={Messages.loadingCollections} />
                ) : state?.error ? (
                  <Alert severity="error" sx={{ ml: 5 }} action={retryButton(() => loadCollections(db))}>
                    {state.error}
                  </Alert>
                ) : cols.length === 0 ? (
                  <Typography variant="body2" color="text.secondary" sx={{ pl: 8, py: 0.5 }}>
                    {Messages.empty}
                  </Typography>
                ) : (
                  <List dense disablePadding>
                    {cols.map((collection) => (
                      <ListItemButton
                        key={collection}
                        title={collection}
                        selected={selected?.db === db && selected.collection === collection}
                        onClick={() => onSelectCollection({ db, collection })}
                        sx={{ pl: 5, pr: 1, borderRadius: 1 }}
                      >
                        <ListItemIcon sx={ICON_SX}>
                          <TableChartOutlinedIcon fontSize="small" color="primary" />
                        </ListItemIcon>
                        <ListItemText
                          primary={collection}
                          slotProps={{ primary: { variant: 'body2', noWrap: true, sx: MONOSPACE_SX } }}
                        />
                      </ListItemButton>
                    ))}
                  </List>
                )}
              </Collapse>
            </li>
          );
        })}
      </List>
    </>
  );
};
