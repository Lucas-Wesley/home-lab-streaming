<script setup>
import { inject, onBeforeUnmount, onMounted, ref } from 'vue'
import Icone from './Icone.vue'
import { api } from './api.js'
import { carregarTelas, telas, tocarNaTela } from './telas.js'

// Kick (S59): os canais do kick.com que o Lucas segue, com quem está ao vivo agora. A live vai para a
// TV ou o projetor pelo servidor (que não tem app do Kick); no celular, abre o próprio kick.com.
const recado = inject('recado')
const canais = ref([])
const carregado = ref(false)
const erro = ref('')
const novo = ref('')
const guardando = ref(false)
const enviando = ref('')
let relogio

// Qualidade da live na tela (S60). A melhor do Kick é 1080p a 60 quadros (~9 Mbps); se o projetor ou
// o Wi-Fi engasgar, 720p60 pesa um terço. Fica guardada neste aparelho para as próximas vezes.
const QUALIDADES = [
  { altura: 0, nome: 'Melhor', detalhe: '1080p60' },
  { altura: 720, nome: '720p', detalhe: '60 quadros' },
  { altura: 480, nome: '480p', detalhe: '' },
  { altura: 360, nome: '360p', detalhe: '' },
]
const qualidade = ref(Number(localStorage.getItem('kick-qualidade')) || 0)
function escolherQualidade(altura) {
  qualidade.value = altura
  localStorage.setItem('kick-qualidade', String(altura))
}

async function carregar() {
  try {
    canais.value = await api('/api/kick', { tempo: 20000 })
    erro.value = ''
  } catch (e) {
    erro.value = e.status === 0 ? 'Sem conexão: o Kick só abre na rede de casa.' : e.message
  } finally {
    carregado.value = true
  }
}

async function guardar() {
  if (!novo.value.trim()) return
  guardando.value = true
  try {
    const c = await api('/api/kick', { metodo: 'POST', corpo: { canal: novo.value }, tempo: 15000 })
    novo.value = ''
    recado(`${c.nome} entrou na lista.`)
    await carregar()
  } catch (e) {
    recado(e.message, true)
  } finally {
    guardando.value = false
  }
}

async function apagar(c) {
  if (!confirm(`Tirar ${c.nome} da lista?`)) return
  try {
    await api(`/api/kick/${c.id}`, { metodo: 'DELETE' })
    canais.value = canais.value.filter((x) => x.id !== c.id)
  } catch (e) {
    recado(e.message, true)
  }
}

async function naTela(c, tela) {
  enviando.value = `${c.id}:${tela.id}`
  try {
    await tocarNaTela(tela, `kick:${c.id}`, { capa: c.foto, qualidade: qualidade.value })
    location.hash = `#/controle/${encodeURIComponent(tela.id)}`
  } catch (e) {
    recado(e.message, true)
    carregarTelas(true)
  } finally {
    enviando.value = ''
  }
}

const assistindo = (n) => (n >= 1000 ? `${(n / 1000).toLocaleString('pt-BR', { maximumFractionDigits: 1 })} mil` : String(n))

onMounted(() => {
  carregar()
  carregarTelas()
  relogio = setInterval(() => document.visibilityState === 'visible' && carregar(), 60000)
})
onBeforeUnmount(() => clearInterval(relogio))
</script>

<template>
  <div class="pagina kick">
    <h1>Kick</h1>
    <p class="suave explicacao">Lives do kick.com na TV e no projetor. No celular, o botão abre o próprio Kick, com o chat.</p>

    <form class="novo" @submit.prevent="guardar">
      <input v-model="novo" class="campo" placeholder="Nome do canal ou link (kick.com/nome)" autocapitalize="off" autocomplete="off" aria-label="Canal do Kick" />
      <button class="botao principal" :disabled="guardando || !novo.trim()">{{ guardando ? 'Procurando…' : 'Adicionar' }}</button>
    </form>

    <div class="qualidade">
      <span class="rotulo-pequeno">Qualidade na tela</span>
      <div class="pilulas" role="radiogroup" aria-label="Qualidade na tela">
        <button
          v-for="q in QUALIDADES"
          :key="q.altura"
          type="button"
          class="pilula"
          :class="{ ativa: qualidade === q.altura }"
          role="radio"
          :aria-checked="qualidade === q.altura"
          :title="q.detalhe"
          @click="escolherQualidade(q.altura)"
        >
          {{ q.nome }}<span v-if="q.detalhe" class="detalhe"> · {{ q.detalhe }}</span>
        </button>
      </div>
      <p class="suave dica">Se a imagem travar ou engasgar no projetor, escolha 720p e mande de novo.</p>
    </div>

    <div v-if="erro" class="aviso erro">{{ erro }}</div>
    <p v-else-if="carregado && !canais.length" class="suave vazio">Nenhum canal ainda. Adicione um pelo nome ou pelo link.</p>
    <p v-else-if="!carregado" class="suave vazio">Vendo quem está ao vivo…</p>

    <ul v-if="canais.length" class="lista">
      <li v-for="c in canais" :key="c.id" class="canal" :class="{ 'ao-vivo': c.ao_vivo }">
        <img v-if="c.foto" :src="c.foto" alt="" class="foto" loading="lazy" referrerpolicy="no-referrer" />
        <span v-else class="foto vazia">{{ c.nome.slice(0, 1) }}</span>
        <div class="texto">
          <p class="nome">{{ c.nome }}</p>
          <p v-if="c.ao_vivo" class="estado">
            <span class="chip vivo">Ao vivo</span>
            <span class="suave">{{ assistindo(c.assistindo || 0) }} assistindo</span>
          </p>
          <p v-else class="estado suave">{{ c.erro ? 'O Kick não respondeu agora' : 'Fora do ar' }}</p>
          <p v-if="c.titulo_da_live" class="titulo-da-live">{{ c.titulo_da_live }}</p>
          <div class="linha-acoes">
            <template v-if="c.ao_vivo">
              <button v-for="t in telas" :key="t.id" class="botao principal" :disabled="!!enviando" @click="naTela(c, t)">
                <Icone nome="tela" />{{ enviando === `${c.id}:${t.id}` ? 'Mandando…' : t.nome }}
              </button>
              <a v-if="!telas.length" class="botao" href="#/ajustes/telas">Achar as telas</a>
            </template>
            <a class="botao" :href="`https://kick.com/${c.slug}`" target="_blank" rel="noopener"><Icone nome="externo" />Abrir no Kick</a>
          </div>
        </div>
        <button class="botao icone" aria-label="Tirar da lista" title="Tirar da lista" @click="apagar(c)">
          <Icone nome="fechar" />
        </button>
      </li>
    </ul>
  </div>
</template>

<style scoped>
.kick {
  max-width: 760px;
}

.explicacao {
  margin: -4px 0 16px;
  font-size: 0.9rem;
}

.novo {
  display: flex;
  gap: 8px;
  margin-bottom: 18px;
}

.novo .campo {
  flex: 1;
  min-width: 0;
}

.qualidade {
  margin-bottom: 18px;
}

.rotulo-pequeno {
  color: var(--texto-suave);
  font-size: 0.82rem;
  font-weight: 600;
}

.qualidade .pilulas {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 6px;
}

.qualidade .detalhe {
  opacity: 0.7;
  font-size: 0.85em;
}

.dica {
  margin: 6px 0 0;
  font-size: 0.8rem;
}

.vazio {
  font-size: 0.9rem;
}

.canal {
  display: grid;
  grid-template-columns: auto 1fr auto;
  align-items: start;
  gap: 12px;
  padding: 14px 0;
}

.canal p {
  margin: 0;
}

.foto {
  width: 48px;
  height: 48px;
  border-radius: 50%;
  object-fit: cover;
  background: var(--superficie);
}

.foto.vazia {
  display: grid;
  place-items: center;
  color: var(--texto-suave);
  font-weight: 700;
  text-transform: uppercase;
}

.canal.ao-vivo .foto {
  outline: 2px solid var(--verde);
  outline-offset: 2px;
}

.nome {
  font-weight: 600;
}

.estado {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 3px !important;
  font-size: 0.82rem;
}

.chip.vivo {
  background: color-mix(in srgb, var(--verde) 16%, transparent);
  color: var(--verde);
}

.titulo-da-live {
  margin-top: 4px !important;
  overflow-wrap: anywhere;
  color: var(--texto-suave);
  font-size: 0.88rem;
  line-height: 1.4;
}

.linha-acoes {
  margin-top: 10px;
}

.linha-acoes svg {
  width: 17px;
  height: 17px;
}
</style>
