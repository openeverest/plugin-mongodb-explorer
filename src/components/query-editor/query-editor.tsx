import { useEffect, useRef } from 'react';
import { autocompletion, type CompletionContext, type CompletionResult } from '@codemirror/autocomplete';
import { json, jsonParseLinter } from '@codemirror/lang-json';
import { javascript } from '@codemirror/lang-javascript';
import { linter, type Diagnostic } from '@codemirror/lint';
import { EditorState, Prec } from '@codemirror/state';
import { EditorView, keymap, placeholder } from '@codemirror/view';
import { basicSetup } from 'codemirror';
import { Box, Typography, useTheme } from '@mui/material';
import { MONOSPACE_SX } from 'components/surface.constants';
import {
  type QueryEditorMode,
  mongoOperatorCompletions,
  validateQuerySource,
} from './query-editor.utils';

interface QueryEditorProps {
  label: string;
  mode: QueryEditorMode;
  compact?: boolean;
  value: string;
  onChange: (value: string) => void;
  onRun: () => void;
}

const completionSource =
  (mode: QueryEditorMode) =>
  (context: CompletionContext): CompletionResult | null => {
    const word = context.matchBefore(/\$[A-Za-z]*/);
    if (!word && !context.explicit) return null;
    const options = mongoOperatorCompletions(mode, word?.text ?? '').map((operator) => ({
      label: operator,
      type: 'keyword',
      detail: operator.startsWith('$') && operator.length > 1 ? 'MongoDB/EJSON' : undefined,
    }));
    return options.length === 0
      ? null
      : {
          from: word?.from ?? context.pos,
          options,
        };
  };

function workbenchDiagnostics(mode: QueryEditorMode, view: EditorView): Diagnostic[] {
  const source = view.state.doc.toString();
  const message = validateQuerySource(mode, source);
  if (!message || message === 'Query is not valid JSON.') return [];
  return [
    {
      from: 0,
      to: Math.max(1, Math.min(source.length, 1)),
      severity: 'warning',
      message,
    },
  ];
}

export const QueryEditor = ({ label, mode, compact = false, value, onChange, onRun }: QueryEditorProps) => {
  const theme = useTheme();
  const container = useRef<HTMLDivElement | null>(null);
  const editor = useRef<EditorView | null>(null);
  const valueRef = useRef(value);
  const onChangeRef = useRef(onChange);
  const onRunRef = useRef(onRun);

  valueRef.current = value;
  onChangeRef.current = onChange;
  onRunRef.current = onRun;

  useEffect(() => {
    if (!container.current) return;

    const state = EditorState.create({
      doc: valueRef.current,
      extensions: [
        basicSetup,
        mode === 'mql' ? javascript() : json(),
        EditorView.lineWrapping,
        autocompletion({
          activateOnTyping: true,
          override: [completionSource(mode)],
        }),
        linter(
          (view) =>
            (mode === 'mql' ? [] : jsonParseLinter()(view)).concat(workbenchDiagnostics(mode, view)),
          {
          delay: 250,
          }
        ),
        Prec.highest(
          keymap.of([
            {
              key: 'Mod-Enter',
              run: () => {
                onRunRef.current();
                return true;
              },
            },
          ])
        ),
        placeholder(
          mode === 'mql'
            ? 'db.collection.find({ status: "active" })'
            : mode === 'filter'
              ? '{ }'
              : mode === 'find'
                ? '{ "filter": {} }'
                : '[{ "$match": {} }]'
        ),
        EditorView.contentAttributes.of({
          'aria-label': label,
          'aria-multiline': 'true',
          role: 'textbox',
          spellcheck: 'false',
        }),
        EditorView.theme(
          {
            '&': {
              color: theme.palette.text.primary,
              backgroundColor: theme.palette.background.paper,
              fontSize: '0.8125rem',
            },
            '&.cm-focused': {
              outline: 'none',
            },
            '.cm-content': {
              fontFamily: 'monospace',
              padding: '12px 0',
              caretColor: theme.palette.primary.main,
            },
            '.cm-line': {
              paddingLeft: '12px',
            },
            '.cm-scroller': {
              minHeight: compact ? '72px' : '180px',
              maxHeight: compact ? '150px' : '360px',
              lineHeight: 1.55,
              fontFamily: 'monospace',
            },
            '.cm-gutters': {
              display: 'none',
            },
            '.cm-activeLine, .cm-activeLineGutter': {
              backgroundColor: theme.palette.action.hover,
            },
            '.cm-selectionBackground, &.cm-focused .cm-selectionBackground': {
              backgroundColor: `${theme.palette.primary.main}22`,
            },
            '.cm-cursor': {
              borderLeftColor: theme.palette.primary.main,
            },
            '.cm-tooltip': {
              borderColor: theme.palette.divider,
              backgroundColor: theme.palette.background.paper,
            },
          },
          { dark: theme.palette.mode === 'dark' }
        ),
        EditorView.updateListener.of((update) => {
          if (update.docChanged) onChangeRef.current(update.state.doc.toString());
        }),
      ],
    });

    const view = new EditorView({ state, parent: container.current });
    editor.current = view;
    return () => {
      view.destroy();
      editor.current = null;
    };
  }, [compact, label, mode, theme]);

  useEffect(() => {
    const view = editor.current;
    if (view && view.state.doc.toString() !== value) {
      view.dispatch({
        changes: { from: 0, to: view.state.doc.length, insert: value },
      });
    }
  }, [value]);

  return (
    <Box>
      <Typography
        variant="caption"
        color="text.secondary"
        component="label"
        sx={{ display: 'block', px: 1.5, pt: 1.25, pb: 0.25, fontWeight: 600 }}
      >
        {label}
      </Typography>
      <Box
        ref={container}
        sx={{
          overflow: 'hidden',
          '& .cm-editor': { minHeight: compact ? 72 : 180 },
          '& .cm-content': MONOSPACE_SX,
          '& .cm-gutters': { ...MONOSPACE_SX, display: 'none' },
        }}
      />
    </Box>
  );
};
