import { Button, Group, Stack, Text, TextInput } from '@mantine/core';
import { IconDownload } from '@tabler/icons-react';
import { useEffect, useRef, useState } from 'react';
import { api } from '../api/client';
import type { Job, LinkSummary } from '../api/types';
import { isTerminal, jobOutput, useJobStream } from '../hooks/useJobStream';
import { formatBytes } from '../lib/format';
import { notifyError, notifySuccess } from '../lib/notify';
import { Panel } from './layout';
import { LogViewer } from './LogViewer';
import { StatusBadge } from './StatusBadge';

const fileCount = (count: number) => `${count} file${count === 1 ? '' : 's'}`;

/**
 * Starts a MEGAcmd job for the checked links of one record and shows its live output.
 * The job runs the preflight checks itself, so a blocked download reports its reason here.
 */
export function DownloadPlanner({
  idOrKey,
  selectedLinks,
  onFinished,
}: {
  idOrKey: string;
  selectedLinks: LinkSummary[];
  onFinished?: () => void;
}) {
  const [output, setOutput] = useState('');
  const [starting, setStarting] = useState(false);
  const [job, setJob] = useState<Job | null>(null);
  const reportedJob = useRef<string | null>(null);

  useJobStream(job, setJob);

  useEffect(() => {
    if (job && isTerminal(job.status) && reportedJob.current !== job.id) {
      reportedJob.current = job.id;
      onFinished?.();
    }
  }, [job, onFinished]);

  const selectedBytes = selectedLinks.reduce((total, link) => total + link.size_bytes, 0);

  const startDownload = async () => {
    setStarting(true);
    try {
      const created = await api.createDownload({
        record_id_or_key: idOrKey,
        link_ids: selectedLinks.map((link) => link.id),
        output: output.trim() || null,
      });
      notifySuccess('Download started', `Job ${created.job_id.slice(0, 8)}`);
      try {
        setJob(await api.job(created.job_id));
      } catch {
        setJob({
          id: created.job_id,
          kind: 'download',
          status: created.status,
          created_at: '',
          started_at: null,
          finished_at: null,
          progress: null,
          target: null,
          options: {},
          events: [],
          output_tail: '',
          result: null,
          error: null,
        });
      }
    } catch (err) {
      notifyError('Download failed to start', err);
    } finally {
      setStarting(false);
    }
  };

  const jobRunning = Boolean(job && !isTerminal(job.status));

  return (
    <Panel
      title="Download"
      description="Check the links to download, then start a MEGAcmd job."
      actions={job ? <StatusBadge value={job.status} /> : null}
    >
      <Stack gap="md">
        <Text size="sm" c={selectedLinks.length ? undefined : 'dimmed'}>
          {selectedLinks.length
            ? `${fileCount(selectedLinks.length)} selected · ${formatBytes(selectedBytes)}`
            : 'No links selected.'}
        </Text>
        <TextInput
          label="Output folder"
          description="Leave empty to use the folder template."
          placeholder="Default from settings"
          value={output}
          onChange={(event) => setOutput(event.currentTarget.value)}
        />
        <Button
          leftSection={<IconDownload size={16} />}
          loading={starting}
          disabled={selectedLinks.length === 0 || jobRunning}
          onClick={startDownload}
        >
          Download
        </Button>

        {job ? (
          <Stack gap={8} pt={4} style={{ borderTop: '1px solid var(--rt-border)' }}>
            <Group justify="space-between" gap="xs">
              <Group gap={8}>
                {jobRunning ? <span className="rt-live-dot" /> : null}
                <Text size="sm" fw={650}>
                  MEGAcmd output
                </Text>
              </Group>
              <Text size="xs" c="dimmed" className="rt-mono">
                {job.id.slice(0, 8)}
              </Text>
            </Group>
            {job.error ? (
              <Text size="sm" c="red">
                {job.error}
              </Text>
            ) : null}
            <LogViewer text={jobOutput(job)} placeholder="Waiting for MEGAcmd output…" maxHeight={260} />
          </Stack>
        ) : null}
      </Stack>
    </Panel>
  );
}
