<template>
  <v-container class="pa-0">
    <p class="mb-4 text-medium-emphasis">
      MOS keeps its logs in memory: after a crash or a restart they are gone. Keep a copy, send them to another machine, or both.
      Both are off until you switch them on.
    </p>

    <v-alert v-if="lost" type="error" variant="tonal" class="mb-4 plain">The plugin does not answer: {{ lost }}
      <div><v-btn size="small" variant="outlined" color="on-surface" class="mt-2" @click="load()">Try again</v-btn></div>
    </v-alert>
    <v-alert v-if="status?.damaged" type="error" variant="tonal" class="mb-4 plain">{{ status.damaged }}</v-alert>
    <v-alert v-if="status?.problem" type="warning" variant="tonal" class="mb-4 plain">The last copy failed. {{ status.problem }}</v-alert>

    <template v-if="s">
      <v-card class="mb-4">
        <v-card-title class="text-wrap">Keep a copy</v-card-title>
        <v-card-text>
          <p class="mb-2">
            The logs can hold private data: user names, addresses, names of files and shares. The copy is readable by root only.
          </p>
          <Field label="Where" :note="whereNote">
            <v-select :model-value="s.keep" :items="places" aria-label="Where to keep the copy" hide-details @update:model-value="place" />
          </Field>
          <template v-if="s.keep !== 'off'">
            <Field v-if="s.keep === 'pool'" label="Pool" note="The copy goes to the folder log-keeper on it. It is written only while the pool is mounted, never into memory, and the pool can still be unmounted.">
              <v-select v-model="s.pool" :items="status.pools" aria-label="Pool" hide-details :no-data-text="'MOS has no pool'" />
            </Field>
            <Field label="How often" :note="everyNote(s.keep, s.every)">
              <v-select v-model="s.every" :items="every" aria-label="How often to copy" hide-details />
            </Field>
            <Field label="Size cap, MB" :note="`All kept starts together, ${PLACE[s.keep].least} to ${PLACE[s.keep].most}, ex. ${PLACE[s.keep].cap}. The oldest go first, then the oldest lines. 500 MB are always left free.`">
              <v-text-field v-model.number="s.cap" type="number" aria-label="Size cap in MB" hide-details variant="outlined" density="comfortable" />
            </Field>
            <Field label="Starts to keep" :note="`One folder for each start of the server, 1 to 50, ex. ${PLACE[s.keep].starts}. Older ones are deleted.`">
              <v-text-field v-model.number="s.starts" type="number" aria-label="Starts to keep" hide-details variant="outlined" density="comfortable" />
            </Field>
          </template>
        </v-card-text>
      </v-card>

      <v-card class="mb-4">
        <v-card-title class="text-wrap">Send to another machine</v-card-title>
        <v-card-text>
          <v-alert type="warning" variant="tonal" density="compact" class="mb-2 plain">
            Lines are sent unencrypted, sign-ins included: anyone on the way can read them. Use it inside your own network or a VPN.
            TLS is not offered because the MOS image has no TLS driver for rsyslog.
          </v-alert>
          <Field label="Send" note="New lines of the system log and the sign-in log go to a syslog receiver, ex. a NAS or a log server. Cron lines and what MOS already filters out are not sent, nor what was logged before the plugin started.">
            <v-switch v-model="s.send" color="primary" inset aria-label="Send to another machine" hide-details />
          </Field>
          <template v-if="s.send">
            <Field label="Host" note="Name or IP address of the receiving machine, ex. logs.lan or 192.0.2.10.">
              <v-text-field v-model="s.host" aria-label="Host" hide-details variant="outlined" density="comfortable" />
            </Field>
            <Field label="Port" note="Where the receiver listens; syslog's usual port is 514.">
              <v-text-field v-model.number="s.port" type="number" aria-label="Port" hide-details variant="outlined" density="comfortable" />
            </Field>
            <Field label="Protocol" :note="s.proto === 'udp' ? 'UDP: what most receivers take. A line that does not arrive is lost without anybody knowing.' : 'TCP: while the receiver is down up to 5000 lines wait in memory and are sent later; newer ones are not sent. The server never waits for it.'">
              <v-select v-model="s.proto" :items="[{ title: 'UDP', value: 'udp' }, { title: 'TCP', value: 'tcp' }]" aria-label="Protocol" hide-details />
            </Field>
            <div class="d-flex flex-wrap align-center ga-2 mt-3">
              <State v-if="status.send !== 'off'" :icon="SEND[status.send].icon" :color="SEND[status.send].color"
                :word="SEND[status.send].text" :tip="`${SEND[status.send].text}: ${SEND[status.send].reason}`" />
              <v-btn variant="tonal" color="on-surface" :disabled="!!busy || changed" :loading="busy === 'test'" @click="act('test')">Send a test line</v-btn>
              <Help :text="changed ? 'Save first: the test line goes the way the saved settings say.' : 'Writes one line into the system log, which rsyslog sends like any other. UDP cannot confirm that it arrived.'" />
            </div>
          </template>
        </v-card-text>
      </v-card>

      <v-alert v-if="why" type="info" variant="tonal" density="compact" class="mb-2 plain">{{ why }}</v-alert>
      <v-alert v-if="error" type="error" variant="tonal" class="mb-2 plain">{{ error }}</v-alert>
      <v-alert v-if="done" type="success" variant="tonal" density="compact" class="mb-2 plain">{{ done }}</v-alert>
      <div class="d-flex flex-wrap ga-2 mb-4">
        <v-btn color="primary" :disabled="!!busy || !!why || !(changed || again)" :loading="busy === 'save'" @click="save">Save</v-btn>
        <v-btn variant="text" color="on-surface" :disabled="!!busy || !changed" @click="discard">Discard changes</v-btn>
      </div>

      <v-card>
        <v-card-title class="text-wrap">Kept starts</v-card-title>
        <v-card-text>
          <p class="mb-2">
            <template v-if="status.path">Kept in <code>{{ status.path }}</code><span v-if="status.free_mb">, {{ status.free_mb }} MB free there</span>. </template>
            The files stay there when the plugin is removed.
          </p>
          <v-alert v-if="status.target_problem" type="warning" variant="tonal" density="compact" class="mb-2 plain">{{ status.target_problem }}</v-alert>
          <p v-if="!status.starts.length" class="text-medium-emphasis">Nothing kept yet. Choose a pool or the stick above and save: the first copy is made at once.</p>
          <div class="d-flex flex-wrap ga-2 mb-2">
            <v-btn v-if="status.settings.keep !== 'off'" variant="tonal" color="on-surface" :disabled="!!busy" :loading="busy === 'copy'" @click="act('copy')">Copy now</v-btn>
            <v-btn variant="text" color="on-surface" :disabled="!!busy" @click="load()">Reload</v-btn>
          </div>
          <ul v-if="status.starts.length" class="legend" aria-label="What the icons mean">
            <li v-for="l in legend" :key="l.text"><v-icon :icon="l.icon" :style="{ color: `color-mix(in srgb, rgb(var(--v-theme-${l.color})) 65%, rgb(var(--v-theme-on-surface)))` }" size="18" />{{ l.text }}</li>
          </ul>
          <div v-for="k in status.starts" :key="`${k.place}-${k.id}`" class="start">
            <div class="d-flex flex-wrap align-center ga-2">
              <strong>{{ when(k.started) }}</strong>
              <State :icon="ENDED[k.ended].icon" :color="ENDED[k.ended].color" :word="ENDED[k.ended].text"
                :tip="`${ENDED[k.ended].text}: ${ENDED[k.ended].reason}`" />
              <span class="text-medium-emphasis">{{ size(k.size) }}, {{ k.place === 'stick' ? 'on the stick' : 'on the pool' }}, last copy {{ when(k.copied) }}</span>
            </div>
            <div v-for="f in k.files" :key="f.name" class="d-flex flex-wrap align-center ga-2 file">
              <code class="file-name">{{ f.name }}</code>
              <span class="text-medium-emphasis file-size">{{ size(f.size) }}</span>
              <div class="d-flex">
                <v-btn size="small" variant="text" color="on-surface" :aria-label="`Look at the end of ${f.name} of ${when(k.started)}`" @click="look(k, f.name)">Look at the end</v-btn>
                <v-btn size="small" variant="text" color="on-surface" :aria-label="`Download ${f.name} of ${when(k.started)}`" @click="download(k, f.name)">Download</v-btn>
              </div>
            </div>
            <div v-if="shown && shown.id === `${k.place}-${k.id}`" class="mt-1">
              <div class="d-flex flex-wrap align-center ga-2">
                <strong>End of {{ shown.name }}</strong>
                <v-btn size="small" variant="text" color="on-surface" @click="looked.close()">Close</v-btn>
              </div>
              <pre class="log" tabindex="0" :aria-label="`End of ${shown.name}`">{{ shown.text || 'The file is empty.' }}</pre>
            </div>
          </div>
          <v-alert v-if="note" type="info" variant="tonal" density="compact" class="mt-2 plain">{{ note }}</v-alert>
        </v-card-text>
      </v-card>
    </template>
  </v-container>
</template>

<script setup>
import { computed, onMounted, ref } from 'vue';
import { run } from './api.js';
import Field from './Field.vue';
import Help from './Help.vue';
import State from './State.vue';
import { ENDED, EVERY, PLACE, draftAfter, everyNote, newest, previews, problem, size, when, words } from './view.js';

const SEND = {
  running: { text: 'rsyslog is sending', color: 'success', icon: 'mdi-check-circle', reason: 'rsyslog runs with these settings and has not said that it cannot reach the receiver. Over UDP it cannot know.' },
  suspended: { text: 'Receiver not reachable', color: 'error', icon: 'mdi-alert-circle', reason: 'rsyslog said it cannot reach the receiver and tries again every 30 seconds. Check the host, the port and that the receiver listens.' },
  broken: { text: 'Not sending', color: 'error', icon: 'mdi-alert-circle', reason: 'rsyslog is not running with the saved settings. Press Save to apply them again.' },
};
const places = [{ title: 'Off', value: 'off' }, { title: 'On a pool', value: 'pool' }, { title: 'On the MOS stick (small copy)', value: 'stick' }];

const status = ref(null);
// Only the states that are in the list.
const legend = computed(() => Object.entries(ENDED).filter(([key]) => status.value.starts.some((k) => k.ended === key)).map(([, l]) => l));
const s = ref(null);
const busy = ref('');
const error = ref('');
const done = ref('');
const lost = ref('');
const note = ref('');
const shown = ref(null);

const reading = newest();
const failedSave = ref(false);
// Save stays usable when applying failed, also where nothing differs from what was stored.
const again = computed(() => failedSave.value || status.value?.send === 'broken');

const every = computed(() => (EVERY[s.value.keep] || []).map(([value, title]) => ({ value, title })));
const why = computed(() => (s.value ? problem(s.value) : ''));
const changed = computed(() => !!s.value && JSON.stringify(words(s.value)) !== JSON.stringify(words(status.value.settings)));
const whereNote = computed(() => ({
  off: 'Nothing is kept: after a restart the logs are gone, as MOS does it.',
  pool: 'On your disks. The usual choice: room for weeks of starts, and no wear on the stick.',
  stick: 'For a server without a pool, or to keep logs when a pool fails. Small and seldom written: the stick is flash, and MOS needs its room for updates.',
})[s.value.keep]);

function discard() {
  s.value = { ...status.value.settings };
}

function place(keep) {
  s.value.keep = keep;
  const p = PLACE[keep];
  if (p) Object.assign(s.value, { every: p.every, cap: p.cap, starts: p.starts });
  if (keep === 'pool' && !s.value.pool) s.value.pool = status.value.pools[0] || '';
}

// sent: the words of a save that worked, so that only changes made after it are kept.
async function load(sent) {
  const last = reading();
  try {
    const answer = await run('status');
    if (!last()) return;
    s.value = draftAfter(s.value, Array.isArray(sent) ? sent : status.value && words(status.value.settings), answer.settings);
    status.value = answer;
    lost.value = '';
  } catch (e) {
    if (last()) lost.value = e.message;
  }
}

async function call(what, args) {
  busy.value = what;
  error.value = '';
  done.value = '';
  try {
    done.value = (await run(what, ...args)).text;
  } catch (e) {
    error.value = e.message;
  }
  if (what === 'save') failedSave.value = !!error.value;
  await load(what === 'save' && !error.value ? args : undefined);
  busy.value = '';
}

const act = (what) => call(what, []);
const save = () => call('save', words(s.value));

const looked = previews((v) => { shown.value = v; });

function look(k, name) {
  note.value = '';
  return looked.look(
    async () => ({ id: `${k.place}-${k.id}`, name, text: (await run('view', k.place, k.id, name)).text }),
    (e) => { note.value = e.message; },
  );
}

async function download(k, name) {
  note.value = '';
  try {
    const answer = await run('get', k.place, k.id, name);
    const bytes = Uint8Array.from(atob(answer.b64), (c) => c.charCodeAt(0));
    const link = document.createElement('a');
    link.href = URL.createObjectURL(new Blob([bytes], { type: 'text/plain' }));
    link.download = `${k.id}-${name}.log`;
    link.click();
    URL.revokeObjectURL(link.href);
    if (answer.sent < answer.size) note.value = `The download holds the last ${size(answer.sent)} of ${size(answer.size)}: MOS carries no more in one answer. The whole file is ${answer.path}.`;
  } catch (e) {
    note.value = e.message;
  }
}

onMounted(() => load());
</script>

<style scoped>
/* Every second start has a shade of its own. */
.start:where(:nth-child(even of .start)) { background: rgba(var(--v-theme-on-surface), 0.04); }
.legend { display: flex; flex-wrap: wrap; gap: 4px 16px; list-style: none; padding: 0; margin: 0 0 8px; font-size: 0.8125rem; }
.legend li { display: inline-flex; align-items: center; gap: 4px; }
.start { padding: 12px 4px; border-top: 1px solid rgba(var(--v-border-color), var(--v-border-opacity)); overflow-wrap: anywhere; }
.file-name { min-width: 7rem; }
.file-size { min-width: 5rem; }
.log { max-height: 24rem; overflow: auto; font-size: 0.75rem; white-space: pre-wrap; overflow-wrap: anywhere; padding: 8px; border: 1px solid rgba(var(--v-border-color), var(--v-border-opacity)); border-radius: 4px; }
.plain :deep(.v-alert__content) { overflow-wrap: anywhere; color: rgb(var(--v-theme-on-surface)); }
</style>
