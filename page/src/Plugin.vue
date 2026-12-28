<template>
  <v-container class="pa-0">
    <v-card class="mb-4">
      <v-card-title class="text-wrap">Apprise notifications</v-card-title>
      <v-card-text>
        <p class="mb-2">
          Sends MOS's notifications on to the places below, with the Apprise library. It works beside the providers on
          MOS's own notifications page and changes none of them, so they keep working if this plugin does not.
        </p>
        <p class="text-caption">
          No Docker and no array needed, so it can still tell you when one of them fails. Addresses in your own network
          are allowed. A redirect to another server is not followed, because the secret would go with it.
        </p>
      </v-card-text>
    </v-card>

    <v-alert v-if="error" type="error" variant="tonal" class="mb-4" role="alert">{{ error }}</v-alert>
    <template v-if="state">
      <v-alert v-if="!state.running" type="error" variant="tonal" class="mb-4">
        <p class="mb-2">The service of this plugin is not running, so nothing is sent from here. MOS's own providers are not affected.</p>
        <v-btn size="small" :loading="busy" @click="act('start')">Start it</v-btn>
      </v-alert>
      <v-alert v-if="state.provider === 'missing'" type="warning" variant="tonal" class="mb-4">
        <p class="mb-2">MOS does not send its notifications to this plugin: the provider mos-apprise is not there or points elsewhere.</p>
        <v-btn size="small" :loading="busy" @click="act('setup')">Connect</v-btn>
      </v-alert>
      <v-alert v-if="state.provider === 'off'" type="warning" variant="tonal" class="mb-4">
        The provider mos-apprise is switched off on MOS's notifications page (Settings, Notifications). Switch it on
        there to get messages here.
      </v-alert>
      <v-alert v-if="state.provider === 'foreign'" type="error" variant="tonal" class="mb-4">
        A provider called mos-apprise exists that this plugin did not make. It was left alone. Rename or delete it on
        MOS's notifications page, then press Connect.
        <div class="mt-2"><v-btn size="small" :loading="busy" @click="act('setup')">Connect</v-btn></div>
      </v-alert>
      <v-alert v-if="held.length" type="info" variant="tonal" class="mb-4">
        MOS's notifications page lets only {{ state.mosLevels.join(', ') }} through to this plugin, so
        {{ held.join(', ') }} never arrives here. Change it at Settings, Notifications, mos-apprise.
      </v-alert>

      <v-card v-for="d in state.destinations" :key="d.id" class="mb-3" variant="outlined">
        <v-card-text class="text-break">
          <div class="d-flex flex-wrap align-center ga-2 mb-1">
            <strong>{{ d.name }}</strong>
            <v-chip size="small">{{ serviceOf(d.service)?.name }}</v-chip>
            <v-chip size="small" :color="badge(d).color">{{ badge(d).label }}</v-chip>
            <Help :text="badge(d).help" />
          </div>
          <div>{{ d.summary }}</div>
          <div>Gets: {{ d.levels.join(', ') }}</div>
          <div>Last sent: {{ when(d.status.lastSent) || 'nothing since the server started' }}</div>
          <div v-if="d.status.lastError" class="text-error">
            Last error, {{ when(d.status.errorAt) }}: {{ d.status.lastError }}
          </div>
          <div v-if="d.status.waiting">{{ d.status.waiting }} waiting to be sent.</div>
          <div v-if="d.status.dropped">{{ d.status.dropped }} dropped, because 50 were already waiting.</div>
          <v-alert v-if="tests[d.id]" :type="tests[d.id].ok ? 'success' : 'error'" variant="tonal" class="mt-2" role="status">
            {{ tests[d.id].text }}
          </v-alert>
        </v-card-text>
        <v-card-actions class="flex-wrap">
          <v-btn :loading="testing === d.id" :disabled="!!testing" @click="test(d)">Test</v-btn>
          <Help text="Sends one test message now, also when the destination is off, and shows what the service answered. Test messages are not retried." />
          <v-btn @click="edit(d)">Edit</v-btn>
          <v-btn color="error" :disabled="busy" @click="del(d)">{{ confirm === d.id ? 'Delete for good?' : 'Delete' }}</v-btn>
        </v-card-actions>
      </v-card>

      <p v-if="!state.destinations.length && !form" class="mb-3">No destination yet, so nothing is sent from here.</p>
      <v-btn v-if="!form" color="primary" prepend-icon="mdi-plus" class="mb-4" @click="edit()">Add a destination</v-btn>

      <v-card v-if="form" ref="formCard" class="mb-4">
        <v-card-title class="text-wrap">{{ form.id ? 'Change destination' : 'New destination' }}</v-card-title>
        <v-card-text>
          <div class="row">
            <label class="name" for="f-service">Service</label>
            <div class="control m">
              <v-select
                id="f-service" v-model="form.service" :items="state.services" item-title="name" item-value="key"
                variant="outlined" density="compact" hide-details aria-describedby="f-service-note"
                @update:model-value="form.values = defaults($event)"
              />
              <p id="f-service-note" class="note">{{ service.note }}</p>
            </div>
          </div>
          <div class="row">
            <label class="name" for="f-name">Name</label>
            <div class="control m">
              <v-text-field
                id="f-name" v-model="form.name" :placeholder="service.name" variant="outlined" density="compact"
                hide-details persistent-placeholder maxlength="60" aria-describedby="f-name-note"
              />
              <p id="f-name-note" class="note">Shown here and in failure notices, ex. My phone.</p>
            </div>
          </div>
          <div v-for="f in service.fields" :key="form.service + f.key" class="row">
            <label class="name" :for="'f-v-' + f.key">{{ f.label + (f.optional ? ' (optional)' : '') }}</label>
            <div class="control" :class="widthOf(f)">
              <v-select
                v-if="f.options" :id="'f-v-' + f.key" v-model="form.values[f.key]" :items="f.options" item-title="label"
                item-value="value" variant="outlined" density="compact" hide-details :aria-describedby="'f-v-' + f.key + '-note'"
              />
              <v-text-field
                v-else :id="'f-v-' + f.key" v-model="form.values[f.key]"
                :type="f.secret && !shown[f.key] ? 'password' : 'text'"
                :placeholder="kept(f) ? 'saved; leave empty to keep it' : f.example"
                variant="outlined" density="compact" hide-details persistent-placeholder autocomplete="off"
                :aria-describedby="'f-v-' + f.key + '-note'"
                :append-inner-icon="f.secret ? (shown[f.key] ? 'mdi-eye-off' : 'mdi-eye') : undefined"
                @click:append-inner="shown[f.key] = !shown[f.key]"
              />
              <p :id="'f-v-' + f.key + '-note'" class="note">
                {{ f.hint + (f.options ? '' : ' Ex. ' + f.example) + (kept(f) ? ' A saved value is never shown again.' : '') }}
              </p>
            </div>
          </div>
          <div class="row">
            <span id="f-levels" class="name">Levels to send</span>
            <div class="control l">
              <div class="d-flex flex-wrap ga-2" role="group" aria-labelledby="f-levels" aria-describedby="f-levels-note">
                <v-checkbox v-for="l in state.levels" :key="l" v-model="form.levels" :value="l" :label="l" hide-details density="compact" />
              </div>
              <p id="f-levels-note" class="note">
                The level MOS gives each message. alert: something failed, ex. a disk. warning: needs a look. normal:
                ordinary news, ex. a finished job. info: chatter MOS normally keeps to its own page.
              </p>
            </div>
          </div>
          <div class="row">
            <label class="name" for="f-enabled">Send here</label>
            <div class="control m">
              <v-switch
                id="f-enabled" v-model="form.enabled" color="primary" hide-details density="compact"
                aria-describedby="f-enabled-note"
              />
              <p id="f-enabled-note" class="note">
                {{ form.enabled ? 'On: messages are sent here.' : 'Off: kept, but nothing is sent here.' }}
              </p>
            </div>
          </div>
          <p v-if="formError" class="text-error mt-2" role="alert">{{ formError }}</p>
        </v-card-text>
        <v-card-actions>
          <v-btn color="primary" :loading="busy" @click="submit">Save</v-btn>
          <v-btn @click="form = null">Cancel</v-btn>
        </v-card-actions>
      </v-card>

      <p class="text-caption">
        A failed send is tried again after 30 seconds, 2 minutes and 10 minutes. Then MOS gets a warning, which also goes
        to MOS's own providers, at most once an hour per destination. Waiting messages and the last sent and error times
        are kept in memory and are empty after a restart. The saved destinations, secrets included, are in
        /boot/optional/plugins/apprise, unencrypted, like MOS's own provider files. The service listens on
        127.0.0.1:{{ state.port }} only.
      </p>
    </template>
    <v-progress-circular v-else-if="!error" indeterminate aria-label="Loading" />
  </v-container>
</template>

<script setup>
import { computed, nextTick, onMounted, onUnmounted, reactive, ref } from 'vue';
import { run, save } from './api.js';
import Help from './Help.vue';

const state = ref(null);
const error = ref('');
const formError = ref('');
const busy = ref(false);
const testing = ref('');
const confirm = ref('');
const form = ref(null);
const formCard = ref(null);
const shown = reactive({});
const tests = reactive({});

const serviceOf = (key) => state.value.services.find((s) => s.key === key);
const service = computed(() => serviceOf(form.value.service));
const old = computed(() => state.value.destinations.find((d) => d.id === form.value.id));
const kept = (f) => f.secret && old.value?.service === form.value.service && old.value.set.includes(f.key);
const held = computed(() => {
  if (state.value.provider !== 'connected') return [];
  const wanted = new Set(state.value.destinations.filter((d) => d.enabled).flatMap((d) => d.levels));
  return [...wanted].filter((l) => !state.value.mosLevels.includes(l));
});

function badge(d) {
  if (!d.enabled) return { label: 'off', color: undefined, help: 'Kept, but nothing is sent here.' };
  if (d.status.retrying) return { label: 'retrying', color: 'warning', help: 'The last send failed and will be tried again.' };
  if (d.status.lastError) return { label: 'failed', color: 'error', help: 'The last message could not be sent after all tries. The reason is below.' };
  return { label: 'on', color: 'success', help: 'Messages of the levels below are sent here.' };
}
const when = (t) => (t ? new Date(t).toLocaleString() : '');

const defaults = (key) => ({ ...({ ntfy: { server: 'https://ntfy.sh' }, email: { security: 'starttls' } }[key]) });
// A field as wide as what goes into it.
const widthOf = (f) => (f.key === 'port' ? 'xs' : f.secret ? 'l' : 'm');

function edit(d) {
  formError.value = '';
  Object.keys(shown).forEach((k) => delete shown[k]);
  form.value = d
    ? { id: d.id, service: d.service, name: d.name, values: { ...defaults(d.service), ...d.values }, levels: [...d.levels], enabled: d.enabled }
    : { id: '', service: state.value.services[0].key, name: '', values: {}, levels: ['warning', 'alert'], enabled: true };
  nextTick(() => formCard.value?.$el.scrollIntoView({ block: 'nearest' }));
}

async function guard(work, into = error) {
  busy.value = true;
  into.value = '';
  try {
    await work();
  } catch (e) {
    into.value = e.message;
  } finally {
    busy.value = false;
  }
}
// A test result or a refresh that was asked for before a change says nothing about what is
// there after it: count the changes and drop what is older.
let refreshes = 0;
const changed = {};
const forget = (id) => {
  changed[id] = (changed[id] || 0) + 1;
  delete tests[id];
};
const act = (...args) =>
  guard(async () => {
    refreshes++;
    state.value = await run(...args);
  });
const submit = () =>
  guard(async () => {
    // what was on the form when Save was pressed, also if it is edited or closed meanwhile
    const draft = form.value;
    const sent = JSON.parse(JSON.stringify(draft));
    refreshes++;
    forget(sent.id);
    state.value = await save(sent);
    forget(sent.id);
    if (form.value === draft) form.value = null;
  }, formError);

async function refresh() {
  if (busy.value || testing.value || document.hidden) return;
  const mine = ++refreshes;
  try {
    const now = await run('state');
    if (mine !== refreshes) return;
    state.value = now;
    error.value = '';
  } catch (e) {
    if (mine === refreshes) error.value = e.message;
  }
}

async function del(d) {
  if (confirm.value !== d.id) {
    confirm.value = d.id;
    return;
  }
  confirm.value = '';
  forget(d.id);
  await act('delete', d.id);
}

async function test(d) {
  testing.value = d.id;
  delete tests[d.id];
  const before = changed[d.id];
  const show = (result) => {
    if (changed[d.id] === before) tests[d.id] = result;
  };
  try {
    const r = await run('test', d.id);
    const answers = (r.answers || []).map((a) => `${a.host} answered ${a.status}`).join('; ');
    const said = (r.messages || []).join(' | ');
    const body = !r.ok && r.answers?.length ? ` ${r.answers.at(-1).body}` : '';
    show({ ok: r.ok, text: [r.ok ? 'Sent.' : 'Not sent.', answers && `${answers}.`, said, body].filter(Boolean).join(' ') });
  } catch (e) {
    show({ ok: false, text: e.message });
  } finally {
    testing.value = '';
  }
}

let timer;
onMounted(() => {
  guard(async () => { state.value = await run('state'); });
  timer = setInterval(refresh, 10000);
});
onUnmounted(() => clearInterval(timer));
</script>

<style scoped>
/* One setting a line: name left, field right, the explanation under the field. */
.row {
  display: grid;
  grid-template-columns: minmax(0, 19rem) minmax(0, 1fr);
  gap: 4px 24px;
  max-width: 62rem;
  padding: 10px 0;
  border-bottom: 1px solid color-mix(in srgb, rgb(var(--v-theme-on-surface)) 14%, rgb(var(--v-theme-surface)));
}
.name { font-size: 0.875rem; font-weight: 500; line-height: 1.35; padding-top: 11px; overflow-wrap: anywhere; }
.control { min-width: 0; }
/* the field is as wide as its content needs; the note under it may be wider */
.control.xs > .v-input { max-width: 9rem; }
.control.m > .v-input { max-width: 26rem; }
.control.l > .v-input { max-width: 36rem; }
.note {
  font-size: 0.8125rem;
  line-height: 1.45;
  margin-top: 4px;
  max-width: 36rem;
  overflow-wrap: anywhere;
  color: color-mix(in srgb, rgb(var(--v-theme-on-surface)) 74%, rgb(var(--v-theme-surface)));
}
@media (max-width: 960px) {
  .row { grid-template-columns: minmax(0, 1fr); gap: 2px; }
  .name { padding-top: 0; }
}
</style>
