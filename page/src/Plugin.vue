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
          <v-select
            v-model="form.service" :items="state.services" item-title="name" item-value="key" label="Service"
            :hint="service.note" persistent-hint class="mb-3" @update:model-value="form.values = defaults($event)"
          />
          <v-text-field
            v-model="form.name" label="Name" :placeholder="service.name" hint="Shown here and in failure notices, ex. My phone."
            persistent-hint maxlength="60" class="mb-3"
          />
          <v-text-field
            v-for="f in service.fields" :key="form.service + f.key" v-model="form.values[f.key]"
            :label="f.label + (f.optional ? ' (optional)' : '')"
            :type="f.secret && !shown[f.key] ? 'password' : 'text'"
            :placeholder="kept(f) ? 'saved; leave empty to keep it' : f.example"
            :hint="f.hint + ' Ex. ' + f.example + (kept(f) ? ' A saved value is never shown again.' : '')"
            persistent-hint persistent-placeholder autocomplete="off" class="mb-3"
            :append-inner-icon="f.secret ? (shown[f.key] ? 'mdi-eye-off' : 'mdi-eye') : undefined"
            @click:append-inner="shown[f.key] = !shown[f.key]"
          />
          <div class="d-flex align-center">
            <span>Levels to send</span>
            <Help text="The level MOS gives each message. alert: something failed, ex. a disk. warning: needs a look. normal: ordinary news, ex. a finished job. info: chatter MOS normally keeps to its own page." />
          </div>
          <div class="d-flex flex-wrap ga-2">
            <v-checkbox v-for="l in state.levels" :key="l" v-model="form.levels" :value="l" :label="l" hide-details density="compact" />
          </div>
          <v-switch
            v-model="form.enabled" color="primary" hide-details
            :label="form.enabled ? 'On: messages are sent here' : 'Off: kept, but nothing is sent here'"
          />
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

const defaults = (key) => (key === 'ntfy' ? { server: 'https://ntfy.sh' } : {});

function edit(d) {
  formError.value = '';
  Object.keys(shown).forEach((k) => delete shown[k]);
  form.value = d
    ? { id: d.id, service: d.service, name: d.name, values: { ...d.values }, levels: [...d.levels], enabled: d.enabled }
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
const act = (...args) => guard(async () => { state.value = await run(...args); });
const submit = () =>
  guard(async () => {
    state.value = await save(form.value);
    delete tests[form.value.id];
    form.value = null;
  }, formError);

async function del(d) {
  if (confirm.value !== d.id) {
    confirm.value = d.id;
    return;
  }
  confirm.value = '';
  await act('delete', d.id);
}

async function test(d) {
  testing.value = d.id;
  delete tests[d.id];
  try {
    const r = await run('test', d.id);
    const answers = (r.answers || []).map((a) => `${a.host} answered ${a.status}`).join('; ');
    const said = (r.messages || []).join(' | ');
    const body = !r.ok && r.answers?.length ? ` ${r.answers.at(-1).body}` : '';
    tests[d.id] = { ok: r.ok, text: [r.ok ? 'Sent.' : 'Not sent.', answers && `${answers}.`, said, body].filter(Boolean).join(' ') };
  } catch (e) {
    tests[d.id] = { ok: false, text: e.message };
  } finally {
    testing.value = '';
  }
}

let timer;
onMounted(() => {
  guard(async () => { state.value = await run('state'); });
  timer = setInterval(async () => {
    if (busy.value || testing.value || document.hidden) return;
    try {
      state.value = await run('state');
      error.value = '';
    } catch (e) {
      error.value = e.message;
    }
  }, 10000);
});
onUnmounted(() => clearInterval(timer));
</script>
