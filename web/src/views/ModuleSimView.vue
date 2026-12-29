<template>
  <div class="mod-layout">
    <!-- 左侧 3D 视口 -->
    <div class="viewport-col">
      <div ref="stageRef" class="stage" />

      <div class="vp-top-bar">
        <button class="btn btn-sm" @click="router.push('/')">← 返回实训台</button>
        <div class="mod-title-chip card">
          <strong>{{ meta.title }}</strong>
          <span class="badge badge-muted">{{ meta.spec }}</span>
          <span class="badge" :class="isRunning ? 'badge-ok' : 'badge-muted'">
            {{ isRunning ? '运行中' : '已停止' }}
          </span>
        </div>
        <div class="vp-actions">
          <button class="btn btn-sm" @click="vp?.resetView()">复位视角</button>
          <button class="btn btn-sm" :class="{ 'btn-primary': wire }" @click="toggleWire">线框</button>
          <button class="btn btn-sm btn-danger" @click="plantAction('estop', { value: !plant?.estop })">
            {{ plant?.estop ? '复位急停' : '触发急停' }}
          </button>
        </div>
      </div>

      <div v-if="plant && plant.alarms.length" class="alarm-strip">
        <span class="dot" /> {{ plant.alarms.join(' · ') }}
        <button class="btn btn-sm" style="margin-left:auto" @click="plantAction('reset_faults')">全局复位</button>
      </div>
    </div>

    <!-- 右侧模块专属调试控制面板 -->
    <aside class="ctrl-col card">
      <!-- 按需仿真启停栏（每页独立，退出自动停止） -->
      <div class="panel-section run-section">
        <div class="run-row">
          <button
            class="btn"
            :class="isRunning ? 'btn-danger' : 'btn-ok'"
            style="flex:1;padding:8px 10px"
            @click="toggleModuleRun"
          >
            {{ isRunning ? '■ 停止本模块仿真' : '▶ 启动本模块仿真' }}
          </button>
          <button class="btn btn-sm" @click="showMapPanel = !showMapPanel">
            {{ showMapPanel ? '收起点位' : '点位配置' }}
          </button>
        </div>
        <div class="tip-sm">
          {{ isRunning ? '当前模块正在与 PLC 地址实时交互，退出本页面即自动停止。' : '请先在下方确认/修改 PLC 点位映射，再点击「启动本模块仿真」。' }}
        </div>
      </div>

      <!-- 本模块 PLC 点位配置面板（localStorage 持久化，仅提醒冲突） -->
      <div v-if="showMapPanel" class="panel-section map-panel">
        <div class="map-head">
          <h4 class="section-title" style="margin:0">本模块 PLC 点位映射（留空=解绑）</h4>
          <button class="btn btn-sm btn-ghost" @click="resetModuleMappings">恢复默认</button>
        </div>
        <div class="map-table">
          <div class="map-row map-hdr">
            <span>点位名称</span>
            <span>Mapped</span>
            <span>Direct</span>
            <span>Modbus</span>
          </div>
          <div v-for="t in moduleTagDefs" :key="t.id" class="map-row">
            <span class="map-lbl" :title="t.id">{{ t.label }} <small class="mono">({{ t.dir }})</small></span>
            <input
              v-model="draftOf(t).addr"
              class="input input-xs mono"
              placeholder="空"
              @change="commitTagAddr(t.id, 'addr')"
              @blur="commitTagAddr(t.id, 'addr')"
              @keydown.enter="($event.target as HTMLInputElement).blur()"
            />
            <input
              v-model="draftOf(t).directAddr"
              class="input input-xs mono"
              :disabled="t.dir !== 'in'"
              :placeholder="t.dir === 'in' ? '空' : '-'"
              @change="commitTagAddr(t.id, 'directAddr')"
              @blur="commitTagAddr(t.id, 'directAddr')"
              @keydown.enter="($event.target as HTMLInputElement).blur()"
            />
            <input
              v-model="draftOf(t).modbusAddr"
              class="input input-xs mono"
              placeholder="空"
              @change="commitTagAddr(t.id, 'modbusAddr')"
              @blur="commitTagAddr(t.id, 'modbusAddr')"
              @keydown.enter="($event.target as HTMLInputElement).blur()"
            />
          </div>
        </div>
        <div v-if="mapFormatHints.length" class="map-fmt-warn">{{ mapFormatHints[0] }}</div>
        <AddressConflictAlert :conflicts="moduleConflicts" />
      </div>

      <!-- ==================== 1. PLC ==================== -->
      <template v-if="modId === 'plc'">
        <div class="panel-section">
          <h4 class="section-title">预设实训联动逻辑包（虚拟 PLC 生效）</h4>
          <select class="select" style="width:100%" :disabled="!isRunning" :value="snapshot?.status.preset ?? 'idle'" @change="onPresetChange">
            <option v-for="pr in presets" :key="pr.id" :value="pr.id">{{ pr.label }}</option>
          </select>
          <div class="tip-sm">
            切换真机时请在右上角控制器弹窗选择 SLMP 3E / Modbus TCP / 透传；同一套 3D 场景无需改动。
          </div>
        </div>

        <div class="panel-section">
          <h4 class="section-title">软元件分组监视与强制（{{ snapshot?.profile.name }}）</h4>
          <div class="tabs">
            <button
              v-for="g in registerTabs"
              :key="g"
              class="tab-btn"
              :class="{ active: regGroup === g }"
              @click="regGroup = g"
            >
              {{ g === 'CUSTOM' ? '自定义' : g }}
            </button>
          </div>
          <div class="reg-table">
            <div v-for="r in filteredRegs" :key="r.addr + (r.tagId ?? '')" class="reg-row">
              <span class="mono reg-addr">{{ r.addr }}</span>
              <span class="reg-label">{{ r.label || '备用' }}</span>
              <span v-if="r.type === 'bool'" class="badge" :class="r.value ? 'badge-ok' : 'badge-muted'">
                {{ r.value ? 'ON' : 'OFF' }}
              </span>
              <span v-else class="mono reg-val">{{ formatNum(r.value) }}</span>
              <button
                v-if="r.tagId && r.type === 'bool'"
                class="btn btn-sm"
                :class="r.forced ? 'btn-primary' : ''"
                :disabled="!isRunning"
                @click="toggleForceBool(r.tagId, r.value, r.forced)"
              >
                {{ r.forced ? '解强' : '翻转' }}
              </button>
            </div>
          </div>
        </div>
      </template>

      <!-- ==================== 2. 伺服驱动器 & 丝杆滑台 ==================== -->
      <fieldset v-else-if="modId === 'servo' && plant" :disabled="!isRunning" class="mod-fs">
        <div class="panel-section">
          <h4 class="section-title">双伺服与丝杆滑台遥测</h4>
          <div class="kpi-grid">
            <div class="kpi-box">
              <div class="kpi-label">滑台位置 (行程 0–400)</div>
              <div class="kpi-value">{{ plant.servo.posMm.toFixed(2) }} <small>mm</small></div>
            </div>
            <div class="kpi-box">
              <div class="kpi-label">当前速度</div>
              <div class="kpi-value">{{ plant.servo.velMms.toFixed(1) }} <small>mm/s</small></div>
            </div>
            <div class="kpi-box">
              <div class="kpi-label">累计脉冲</div>
              <div class="kpi-value">{{ plant.servo.pulseCount }}</div>
            </div>
            <div class="kpi-box">
              <div class="kpi-label">从轴 #2 随动转速</div>
              <div class="kpi-value">{{ Math.round(plant.servo.servo2Rpm) }} <small>rpm</small></div>
            </div>
          </div>
          <div class="status-chips">
            <span class="badge" :class="plant.servo.enabled ? 'badge-ok' : 'badge-warn'">使能: {{ plant.servo.enabled ? 'ON' : 'OFF' }}</span>
            <span class="badge" :class="plant.servo.limitLeft ? 'badge-danger' : 'badge-muted'">左硬限位</span>
            <span class="badge" :class="plant.servo.limitRight ? 'badge-danger' : 'badge-muted'">右硬限位</span>
            <span class="badge" :class="plant.servo.softLimitHit ? 'badge-warn' : 'badge-muted'">软限位拦截</span>
          </div>
        </div>

        <div class="panel-section">
          <h4 class="section-title">定位与点动控制</h4>
          <div class="field-row">
            <span>目标位置 (mm)</span>
            <input v-model.number="servoTarget" type="number" min="0" max="400" class="input mono" style="width:90px" />
          </div>
          <div class="field-row">
            <span>速度 (mm/s)</span>
            <input v-model.number="servoSpeed" type="range" min="10" max="200" style="width:120px" @input="writeOutput('axis_speed_mms', servoSpeed)" />
            <span class="mono" style="width:42px;text-align:right">{{ servoSpeed }}</span>
          </div>
          <div class="field-row">
            <span>电子齿轮比</span>
            <input v-model.number="servoGear" type="range" min="0.5" max="3" step="0.1" style="width:120px" @input="writeOutput('axis_gear_ratio', servoGear)" />
            <span class="mono" style="width:42px;text-align:right">×{{ servoGear.toFixed(1) }}</span>
          </div>
          <div class="btn-row">
            <button class="btn" :class="plant.servo.enabled ? 'btn-ok' : ''" @click="writeOutput('axis_cmd_enable', !plant.servo.enabled)">
              {{ plant.servo.enabled ? '使能 ON' : '使能 OFF' }}
            </button>
            <button class="btn btn-primary" @click="triggerMove">绝对定位</button>
            <button class="btn" @click="pulseCmd('axis_cmd_home')">回原点</button>
            <button class="btn" @pointerdown="writeOutput('axis_cmd_jog_neg', true)" @pointerup="writeOutput('axis_cmd_jog_neg', false)" @pointerleave="writeOutput('axis_cmd_jog_neg', false)">点动 −</button>
            <button class="btn" @pointerdown="writeOutput('axis_cmd_jog_pos', true)" @pointerup="writeOutput('axis_cmd_jog_pos', false)" @pointerleave="writeOutput('axis_cmd_jog_pos', false)">点动 +</button>
          </div>
          <div class="btn-row" style="margin-top:8px">
            <button v-for="pt in [20, 120, 200, 320, 385]" :key="pt" class="btn btn-sm" @click="moveTo(pt)">{{ pt }}mm</button>
          </div>
        </div>

        <div class="panel-section">
          <h4 class="section-title">软限位与故障诊断</h4>
          <div class="field-row">
            <span>软限位区间 (mm)</span>
            <div style="display:flex;gap:6px">
              <input v-model.number="softMin" type="number" class="input mono" style="width:62px" />
              <input v-model.number="softMax" type="number" class="input mono" style="width:62px" />
              <button class="btn btn-sm" @click="plantAction('servo_soft_limits', { min: softMin, max: softMax })">设定</button>
            </div>
          </div>
          <div class="btn-row">
            <button class="btn btn-sm btn-danger" @click="plantAction('servo_alarm', { code: 16 })">模拟过载 AL.16</button>
            <button class="btn btn-sm" @click="pulseCmd('axis_cmd_reset')">报警复位</button>
          </div>
        </div>
      </fieldset>

      <!-- ==================== 3. 变频器 & 三相异步电机 ==================== -->
      <fieldset v-else-if="modId === 'vfd' && plant" :disabled="!isRunning" class="mod-fs">
        <div class="panel-section">
          <h4 class="section-title">变频器与电机遥测</h4>
          <div class="kpi-grid">
            <div class="kpi-box">
              <div class="kpi-label">输出频率</div>
              <div class="kpi-value">{{ plant.vfd.freqFb.toFixed(1) }} <small>Hz</small></div>
            </div>
            <div class="kpi-box">
              <div class="kpi-label">电机转速</div>
              <div class="kpi-value">{{ Math.round(plant.vfd.rpmFb) }} <small>rpm</small></div>
            </div>
            <div class="kpi-box">
              <div class="kpi-label">工作电流</div>
              <div class="kpi-value">{{ plant.vfd.currentA.toFixed(2) }} <small>A</small></div>
            </div>
            <div class="kpi-box">
              <div class="kpi-label">故障码</div>
              <div class="kpi-value">{{ plant.vfd.faultCode === 0 ? '正常' : `E.${plant.vfd.faultCode}` }}</div>
            </div>
          </div>
        </div>

        <div class="panel-section">
          <h4 class="section-title">调速与启停控制</h4>
          <div class="field-row">
            <span>控制方式</span>
            <select class="select" :value="plant.vfd.ctrlMode" @change="(e) => writeOutput('vfd_ctrl_mode', Number((e.target as HTMLSelectElement).value))">
              <option :value="0">V/F 恒压频比控制</option>
              <option :value="1">通用磁通矢量控制</option>
            </select>
          </div>
          <div class="field-row">
            <span>频率设定 (0.2–400Hz)</span>
            <input v-model.number="vfdFreq" type="range" min="0.5" max="100" step="0.5" style="width:120px" @input="writeOutput('vfd_freq_set', vfdFreq)" />
            <span class="mono" style="width:52px;text-align:right">{{ vfdFreq.toFixed(1) }}Hz</span>
          </div>
          <div class="btn-row">
            <button class="btn btn-ok" @click="writeOutput('vfd_cmd_rev', false); writeOutput('vfd_cmd_fwd', true)">正转运行</button>
            <button class="btn btn-primary" @click="writeOutput('vfd_cmd_fwd', false); writeOutput('vfd_cmd_rev', true)">反转运行</button>
            <button class="btn" @click="writeOutput('vfd_cmd_fwd', false); writeOutput('vfd_cmd_rev', false)">停机</button>
          </div>
        </div>

        <div class="panel-section">
          <h4 class="section-title">STO 安全停止与故障保护</h4>
          <div class="btn-row">
            <button class="btn btn-sm" :class="plant.vfd.sto ? 'btn-danger' : ''" @click="plantAction('vfd_sto', { value: !plant.vfd.sto })">
              STO 安全停止: {{ plant.vfd.sto ? '激活' : '正常' }}
            </button>
            <button class="btn btn-sm btn-danger" @click="plantAction('vfd_fault', { code: 1 })">过流 OC</button>
            <button class="btn btn-sm btn-danger" @click="plantAction('vfd_fault', { code: 2 })">过压 OV</button>
            <button class="btn btn-sm" @click="pulseCmd('vfd_cmd_reset')">故障复位</button>
          </div>
          <div class="tip-sm">接法说明：星形(Y)接 380V 直驱；三角形(△)配合变频器三相 220V 变频调速。</div>
        </div>
      </fieldset>

      <!-- ==================== 4. 液位透明水箱 ==================== -->
      <fieldset v-else-if="modId === 'liquid' && plant" :disabled="!isRunning" class="mod-fs">
        <div class="panel-section">
          <h4 class="section-title">液位闭环遥测</h4>
          <div class="kpi-grid">
            <div class="kpi-box">
              <div class="kpi-label">连续液位变送</div>
              <div class="kpi-value">{{ plant.tank.levelPct.toFixed(1) }} <small>%</small></div>
            </div>
            <div class="kpi-box">
              <div class="kpi-label">PID 输出</div>
              <div class="kpi-value">{{ plant.tank.pidOutput.toFixed(1) }} <small>%</small></div>
            </div>
          </div>
          <div class="status-chips">
            <span class="badge" :class="plant.tank.pumpOn ? 'badge-ok' : 'badge-muted'">水泵 {{ plant.tank.pumpOn ? '运行' : '停' }}</span>
            <span class="badge" :class="plant.tank.highSwitch ? 'badge-danger' : 'badge-muted'">高液位(≥85%)</span>
            <span class="badge" :class="plant.tank.lowSwitch ? 'badge-warn' : 'badge-muted'">低液位(≤15%)</span>
          </div>
          <div style="margin-top:8px">
            <TrendChart :series="tankSeries" :min-y="0" :max-y="100" :height="140" />
          </div>
        </div>

        <div class="panel-section">
          <h4 class="section-title">控制与干扰测试</h4>
          <div class="btn-row">
            <button class="btn" :class="plant.tank.pidAuto ? 'btn-primary' : ''" @click="writeOutput('tank_pid_auto', !plant.tank.pidAuto)">
              PID 自动: {{ plant.tank.pidAuto ? '开' : '关' }}
            </button>
            <button class="btn" :class="plant.tank.pumpOn ? 'btn-ok' : ''" @click="writeOutput('tank_pump_cmd', !plant.tank.pumpOn)">
              手动水泵
            </button>
            <button class="btn" :class="plant.tank.valveOut ? 'btn-primary' : ''" @click="writeOutput('tank_valve_out_cmd', !plant.tank.valveOut)">
              排水阀
            </button>
          </div>
          <div class="field-row" style="margin-top:8px">
            <span>目标液位 SP (%)</span>
            <input v-model.number="tankSp" type="range" min="10" max="90" style="width:120px" @input="writeOutput('tank_sp_pct', tankSp)" />
            <span class="mono" style="width:38px;text-align:right">{{ tankSp }}%</span>
          </div>
          <div class="field-row">
            <span>手动排水阀开度</span>
            <input v-model.number="tankDrain" type="range" min="0" max="100" style="width:120px" @input="plantAction('tank_drain', { value: tankDrain })" />
            <span class="mono" style="width:38px;text-align:right">{{ tankDrain }}%</span>
          </div>
          <div class="btn-row" style="margin-top:6px">
            <button
              class="btn btn-sm btn-primary"
              @pointerdown="plantAction('manual_pour', { value: 22 })"
              @pointerup="plantAction('manual_pour', { value: 0 })"
              @pointerleave="plantAction('manual_pour', { value: 0 })"
            >
              按住手动加水干扰
            </button>
          </div>
        </div>
      </fieldset>

      <!-- ==================== 5. 称重模块 ==================== -->
      <fieldset v-else-if="modId === 'weighing' && plant" :disabled="!isRunning" class="mod-fs">
        <div class="panel-section">
          <h4 class="section-title">托盘称重与 Modbus TCP 遥测</h4>
          <div class="kpi-grid">
            <div class="kpi-box">
              <div class="kpi-label">净重 (NET)</div>
              <div class="kpi-value">{{ plant.weigh.netG.toFixed(1) }} <small>g</small></div>
            </div>
            <div class="kpi-box">
              <div class="kpi-label">毛重 (GROSS)</div>
              <div class="kpi-value">{{ plant.weigh.grossG.toFixed(1) }} <small>g</small></div>
            </div>
            <div class="kpi-box">
              <div class="kpi-label">皮重 (TARE)</div>
              <div class="kpi-value">{{ plant.weigh.tareG.toFixed(1) }} <small>g</small></div>
            </div>
            <div class="kpi-box">
              <div class="kpi-label">稳定 / 报警</div>
              <div class="kpi-value" style="font-size:14px">
                {{ plant.weigh.overAlarm ? '超重报警' : plant.weigh.stable ? '稳定' : '波动中' }}
              </div>
            </div>
          </div>
        </div>

        <div class="panel-section">
          <h4 class="section-title">放取标准砝码道具</h4>
          <div class="btn-row">
            <button
              v-for="w in ['500g', '1kg', '2kg']"
              :key="w"
              class="btn"
              :class="plant.weigh.weightsOn.includes(w) ? 'btn-primary' : ''"
              @click="plantAction('toggle_weight', { name: w, on: !plant.weigh.weightsOn.includes(w) })"
            >
              {{ plant.weigh.weightsOn.includes(w) ? '取下' : '放上' }} {{ w }}
            </button>
          </div>
          <div class="field-row" style="margin-top:10px">
            <span>超重阈值 (g)</span>
            <input v-model.number="weighThresh" type="number" min="100" max="5000" step="100" class="input mono" style="width:92px" />
            <button class="btn btn-sm" @click="plantAction('weight_thresh', { value: weighThresh })">设定</button>
          </div>
          <div class="btn-row" style="margin-top:8px">
            <button class="btn btn-ok" @click="plantAction('tare')">执行去皮 (TARE)</button>
            <button class="btn" @click="clearWeights">清空托盘</button>
          </div>
        </div>
      </fieldset>

      <!-- ==================== 6. 小型加热模块 & SSR ==================== -->
      <fieldset v-else-if="modId === 'heating' && plant" :disabled="!isRunning" class="mod-fs">
        <div class="panel-section">
          <h4 class="section-title">加热模块与 SSR 遥测</h4>
          <div class="kpi-grid">
            <div class="kpi-box">
              <div class="kpi-label">当前温度</div>
              <div class="kpi-value">{{ plant.heat.tempC.toFixed(1) }} <small>°C</small></div>
            </div>
            <div class="kpi-box">
              <div class="kpi-label">SSR 占空比 / 功率</div>
              <div class="kpi-value">{{ plant.heat.dutyPct.toFixed(0) }}% <small>{{ Math.round(plant.heat.powerW) }}W</small></div>
            </div>
          </div>
          <div class="status-chips">
            <span class="badge" :class="plant.heat.enabled ? 'badge-ok' : 'badge-muted'">加热 {{ plant.heat.enabled ? '使能' : '停止' }}</span>
            <span class="badge" :class="plant.heat.ssrOn ? 'badge-warn' : 'badge-muted'">SSR {{ plant.heat.ssrOn ? '导通' : '断开' }}</span>
            <span class="badge" :class="plant.heat.overTemp ? 'badge-danger' : 'badge-muted'">过温保护</span>
          </div>
          <div style="margin-top:8px">
            <TrendChart :series="heatSeries" :min-y="20" :max-y="140" :height="140" />
          </div>
        </div>

        <div class="panel-section">
          <h4 class="section-title">控温参数与保护</h4>
          <div class="btn-row">
            <button class="btn" :class="plant.heat.enabled ? 'btn-danger' : 'btn-ok'" @click="writeOutput('heat_cmd_on', !plant.heat.enabled)">
              {{ plant.heat.enabled ? '停止加热' : '启动加热' }}
            </button>
            <button class="btn" :class="plant.heat.pidAuto ? 'btn-primary' : ''" @click="writeOutput('heat_pid_auto', !plant.heat.pidAuto)">
              {{ plant.heat.pidAuto ? '自动控温' : '手动占空比' }}
            </button>
          </div>
          <div class="field-row" style="margin-top:8px">
            <span>目标温度 (℃)</span>
            <input v-model.number="heatSp" type="range" min="30" max="150" style="width:120px" @input="writeOutput('heat_sp_c', heatSp)" />
            <span class="mono" style="width:44px;text-align:right">{{ heatSp }}°C</span>
          </div>
          <div class="field-row">
            <span>过温阈值 (℃)</span>
            <input v-model.number="heatMax" type="number" min="50" max="180" class="input mono" style="width:76px" @change="writeOutput('heat_max_c', heatMax)" />
          </div>
          <div v-if="!plant.heat.pidAuto" class="field-row">
            <span>手动占空比</span>
            <input v-model.number="heatDuty" type="range" min="0" max="100" style="width:120px" @input="writeOutput('heat_manual_duty', heatDuty)" />
            <span class="mono" style="width:44px;text-align:right">{{ heatDuty }}%</span>
          </div>
          <div class="btn-row" style="margin-top:8px">
            <button class="btn btn-sm" @click="pulseCmd('heat_cmd_reset')">过温复位（降温后）</button>
          </div>
        </div>
      </fieldset>

      <!-- 通用语义点位快速表 -->
      <div v-if="modId !== 'plc' && moduleRegs.length" class="panel-section">
        <h4 class="section-title">本模块映射寄存器（{{ snapshot?.status.feedbackMode }}）</h4>
        <div class="reg-table compact">
          <div v-for="r in moduleRegs" :key="r.addr + r.tagId" class="reg-row">
            <span class="mono reg-addr">{{ r.addr }}</span>
            <span class="reg-label">{{ r.label }}</span>
            <span class="mono reg-val">{{ typeof r.value === 'boolean' ? (r.value ? 'ON' : 'OFF') : formatNum(r.value) }}</span>
          </div>
        </div>
      </div>
    </aside>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import { onBeforeRouteLeave, useRoute, useRouter } from 'vue-router';
import AddressConflictAlert from '../components/AddressConflictAlert.vue';
import TrendChart, { type ChartSeries } from '../components/TrendChart.vue';
import { fetchIOProfiles } from '../services/api';
import {
  clearTagOverridesForIds,
  findAddressConflicts,
  hintAddrFormat,
  saveTagOverride,
} from '../services/localConfig';
import {
  forceTag,
  historyMap,
  plantAction,
  setModuleEnabled,
  setPreset,
  snapshot,
  updateTagMappings,
  writeOutput,
} from '../services/simClient';
import { type ModuleSceneKind, ModuleViewport } from '../three/scenes/ModuleScenes';
import type { TagAddrPatch, TagMapping } from '../types';

const route = useRoute();
const router = useRouter();
const stageRef = ref<HTMLElement | null>(null);
const wire = ref(false);
let vp: ModuleViewport | null = null;
let activeModId: ModuleSceneKind | '' = '';
const tagDrafts = reactive<Record<string, { addr: string; directAddr: string; modbusAddr: string }>>({});

const validKinds: ModuleSceneKind[] = ['plc', 'servo', 'vfd', 'liquid', 'weighing', 'heating'];
const modId = computed<ModuleSceneKind>(() => {
  const id = String(route.params.id ?? 'plc') as ModuleSceneKind;
  return validKinds.includes(id) ? id : 'plc';
});

const metaMap: Record<ModuleSceneKind, { title: string; spec: string }> = {
  plc: { title: 'PLC 控制器仿真调试', spec: '参数项三 · FX5U 16DI/16DO' },
  servo: { title: '伺服驱动器 (×2) 与丝杆滑台', spec: '参数项四/五 · 行程 400mm ±0.02mm' },
  vfd: { title: '变频器与三相异步电动机', spec: '参数项六/九 · 0.2–400Hz STO' },
  liquid: { title: '液位传感器透明水箱模块', spec: '参数项二十三 · PID 闭环' },
  weighing: { title: '托盘式称重模块', spec: '参数项二十四 · Modbus TCP' },
  heating: { title: '小型加热模块与固态继电器', spec: '参数项十三/二十六 · ≤300W' },
};
const meta = computed(() => metaMap[modId.value]);

const presets = [
  { id: 'idle', label: '自由调试 (idle)' },
  { id: 'plc_basic', label: '实训1：PLC 基本逻辑自锁/互锁' },
  { id: 'servo_pos', label: '实训2：伺服滑台多点往返定位' },
  { id: 'vfd_speed', label: '实训3：变频器阶梯调速演示' },
  { id: 'tank_pid', label: '实训4：液位 PID 自动闭环' },
  { id: 'weigh_alarm', label: '实训5：称重超重阈值报警' },
  { id: 'heat_ctrl', label: '实训6：加热 PID 自动控温' },
];

const plant = computed(() => snapshot.value?.plant ?? null);
const isRunning = computed(() => Boolean(snapshot.value?.enabledModules?.[modId.value]));
const showMapPanel = ref(true);
const regGroup = ref('X');
const servoTarget = ref(200);
const servoSpeed = ref(80);
const servoGear = ref(1.0);
const softMin = ref(10);
const softMax = ref(390);
const vfdFreq = ref(25);
const tankSp = ref(60);
const tankDrain = ref(0);
const weighThresh = ref(2500);
const heatSp = ref(65);
const heatMax = ref(120);
const heatDuty = ref(50);

const registerTabs = computed(() => {
  const base = (snapshot.value?.profile.groups ?? []).map((g) => g.prefix);
  const hasCustom = (snapshot.value?.registers ?? []).some((r) => r.group === 'CUSTOM');
  return hasCustom ? [...base, 'CUSTOM'] : base;
});

const filteredRegs = computed(() =>
  (snapshot.value?.registers ?? []).filter((r) => r.group === regGroup.value),
);

const moduleTagDefs = computed(() =>
  (snapshot.value?.profile.tags ?? []).filter((t) => t.module === modId.value),
);

const moduleConflicts = computed(() => {
  const all = findAddressConflicts(
    snapshot.value?.profile,
    snapshot.value?.sensors,
    snapshot.value?.status.feedbackMode ?? 'mapped',
    snapshot.value?.status.protocol ?? '',
  );
  const myLabels = new Set(moduleTagDefs.value.map((t) => t.label || t.id));
  return all.filter((c) => c.owners.some((o) => myLabels.has(o)));
});

const mapFormatHints = computed(() => {
  const proto = snapshot.value?.status.protocol ?? '';
  const hints: string[] = [];
  for (const t of moduleTagDefs.value) {
    const h = hintAddrFormat(t.addr, proto);
    if (h) hints.push(`${t.label}：${h}`);
  }
  return hints;
});

const moduleRegs = computed(() => {
  const modSet = new Set(moduleTagDefs.value.map((t) => t.id));
  return (snapshot.value?.registers ?? []).filter((r) => r.tagId && modSet.has(r.tagId));
});

const tankSeries = computed<ChartSeries[]>(() => [
  { key: 'lv', label: '实际液位 %', color: '#0284c7', data: historyMap.value.__tank_level ?? [] },
  { key: 'sp', label: '目标 SP %', color: '#c27803', dashed: true, data: historyMap.value.__tank_sp ?? [] },
]);

const heatSeries = computed<ChartSeries[]>(() => [
  { key: 'tmp', label: '实际温度 ℃', color: '#dc2626', data: historyMap.value.__heat_temp ?? [] },
  { key: 'sp', label: '目标 SP ℃', color: '#1e6fb8', dashed: true, data: historyMap.value.__heat_sp ?? [] },
]);

function toggleWire() {
  wire.value = !wire.value;
  vp?.setWire(wire.value);
}

function toggleModuleRun() {
  setModuleEnabled(modId.value, !isRunning.value);
}

function draftOf(t: TagMapping) {
  if (!tagDrafts[t.id]) {
    tagDrafts[t.id] = {
      addr: t.addr ?? '',
      directAddr: t.directAddr ?? '',
      modbusAddr: t.modbusAddr ?? '',
    };
  }
  return tagDrafts[t.id];
}

function syncTagDrafts(force = false) {
  for (const t of moduleTagDefs.value) {
    if (force || !tagDrafts[t.id]) {
      tagDrafts[t.id] = {
        addr: t.addr ?? '',
        directAddr: t.directAddr ?? '',
        modbusAddr: t.modbusAddr ?? '',
      };
    }
  }
}

function commitTagAddr(tagId: string, field: keyof TagAddrPatch) {
  const d = tagDrafts[tagId];
  const cur = moduleTagDefs.value.find((t) => t.id === tagId);
  if (!d || !cur) return;
  const cleaned = d[field].trim();
  const prev = (cur[field] ?? '').trim();
  d[field] = cleaned;
  if (cleaned === prev) return;
  const pid = snapshot.value?.profile.id ?? 'mitsubishi_fx5u';
  const patch: TagAddrPatch = { [field]: cleaned };
  saveTagOverride(pid, tagId, patch);
  updateTagMappings(pid, { [tagId]: patch });
}

async function resetModuleMappings() {
  const pid = snapshot.value?.profile.id ?? 'mitsubishi_fx5u';
  const profs = await fetchIOProfiles().catch(() => []);
  const baseProf = profs.find((p) => p.id === pid);
  if (!baseProf) return;
  const ids: string[] = [];
  const restore: Record<string, TagAddrPatch> = {};
  for (const t of baseProf.tags) {
    if (t.module !== modId.value) continue;
    ids.push(t.id);
    restore[t.id] = {
      addr: t.addr,
      directAddr: t.directAddr ?? '',
      modbusAddr: t.modbusAddr ?? '',
    };
    tagDrafts[t.id] = {
      addr: t.addr,
      directAddr: t.directAddr ?? '',
      modbusAddr: t.modbusAddr ?? '',
    };
  }
  clearTagOverridesForIds(pid, ids);
  if (ids.length) updateTagMappings(pid, restore);
}

function onPresetChange(ev: Event) {
  setPreset((ev.target as HTMLSelectElement).value);
}

function toggleForceBool(tagId: string, val: unknown, forced: boolean) {
  if (forced) {
    forceTag(tagId, false, false);
  } else {
    forceTag(tagId, !Boolean(val), true);
  }
}

function pulseCmd(tagId: string) {
  writeOutput(tagId, true);
  window.setTimeout(() => writeOutput(tagId, false), 150);
}

function triggerMove() {
  writeOutput('axis_target_mm', servoTarget.value);
  pulseCmd('axis_cmd_move');
}

function moveTo(mm: number) {
  servoTarget.value = mm;
  triggerMove();
}

function clearWeights() {
  for (const w of ['500g', '1kg', '2kg']) {
    plantAction('toggle_weight', { name: w, on: false });
  }
}

function formatNum(v: unknown) {
  if (v === undefined || v === null) return '-';
  const n = Number(v);
  if (Number.isNaN(n)) return String(v);
  return Number.isInteger(n) ? String(n) : n.toFixed(1);
}

async function mountScene() {
  vp?.dispose();
  vp = null;
  if (!stageRef.value) return;
  vp = new ModuleViewport(stageRef.value, modId.value, (nodeName) => {
    // 3D 模型表面按钮点击交互
    if (nodeName === 'btn_run') writeOutput('vfd_cmd_fwd', true);
    else if (nodeName === 'btn_stop') {
      writeOutput('vfd_cmd_fwd', false);
      writeOutput('vfd_cmd_rev', false);
    } else if (nodeName === 'sw_run_stop') {
      plantAction('estop', { value: !plant.value?.estop });
    }
  });
  await vp.load();
  if (snapshot.value) vp.updateSnapshot(snapshot.value);
}

function stopCurrentModule() {
  if (activeModId) {
    setModuleEnabled(activeModId, false);
    activeModId = '';
  }
}

onMounted(() => {
  activeModId = modId.value;
  syncTagDrafts(true);
  void mountScene();
});
watch(modId, (next, prev) => {
  // 切换模块时立即停止上一个模块仿真（使用缓存 ID，避免路由离开时退回 plc）
  const toStop = activeModId || prev;
  if (toStop && toStop !== next) {
    setModuleEnabled(toStop, false);
  }
  activeModId = next;
  showMapPanel.value = true;
  syncTagDrafts(true);
  void mountScene();
});
watch(snapshot, (s) => {
  if (s) {
    syncTagDrafts(false);
    if (vp) vp.updateSnapshot(s);
  }
});
onBeforeRouteLeave(() => {
  stopCurrentModule();
});
onBeforeUnmount(() => {
  // 退出页面立即停止本模块仿真
  stopCurrentModule();
  vp?.dispose();
  vp = null;
});
</script>

<style scoped>
.mod-layout {
  display: grid;
  grid-template-columns: 1fr 370px;
  height: 100%;
  width: 100%;
  overflow: hidden;
}
.viewport-col {
  position: relative;
  min-width: 0;
  min-height: 0;
}
.stage {
  width: 100%;
  height: 100%;
}
.vp-top-bar {
  position: absolute;
  top: 12px;
  left: 12px;
  right: 12px;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  pointer-events: none;
}
.vp-top-bar > * {
  pointer-events: auto;
}
.mod-title-chip {
  padding: 5px 12px;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  background: rgba(255, 255, 255, 0.92);
}
.vp-actions {
  margin-left: auto;
  display: flex;
  gap: 6px;
}
.alarm-strip {
  position: absolute;
  bottom: 12px;
  left: 12px;
  right: 12px;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--radius-sm);
  background: rgba(254, 234, 234, 0.95);
  border: 1px solid #f5b8b8;
  color: var(--danger);
  font-weight: 600;
  font-size: 13px;
}
.ctrl-col {
  border-radius: 0;
  border-top: none;
  border-right: none;
  border-bottom: none;
  overflow-y: auto;
  min-height: 0;
  width: 410px;
}
.mod-layout {
  display: grid;
  grid-template-columns: 1fr 410px;
  height: 100%;
  width: 100%;
  overflow: hidden;
}
.run-row {
  display: flex;
  gap: 8px;
  align-items: center;
}
.map-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 6px;
}
.map-table {
  display: flex;
  flex-direction: column;
  gap: 4px;
  max-height: 210px;
  overflow-y: auto;
}
.map-row {
  display: grid;
  grid-template-columns: 1fr 64px 64px 68px;
  gap: 4px;
  align-items: center;
  font-size: 11px;
}
.map-hdr {
  color: #64748b;
  font-weight: 600;
  position: sticky;
  top: 0;
  background: #fff;
  padding-bottom: 2px;
}
.map-lbl {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: #334155;
}
.input-xs {
  padding: 2px 4px;
  font-size: 11px;
  width: 100%;
}
.map-fmt-warn {
  margin-top: 4px;
  font-size: 11px;
  color: #b45309;
}
.mod-fs {
  border: none;
  margin: 0;
  padding: 0;
  min-inline-size: 0;
}
.mod-fs:disabled {
  opacity: 0.58;
}
.status-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 8px;
}
.btn-row {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.tip-sm {
  font-size: 11.5px;
  color: var(--text-muted);
  margin-top: 6px;
}
.tabs {
  display: flex;
  gap: 4px;
  margin-bottom: 8px;
}
.tab-btn {
  padding: 4px 10px;
  border-radius: 5px;
  border: 1px solid var(--border-strong);
  background: #fff;
  cursor: pointer;
  font-weight: 600;
  font-size: 12px;
}
.tab-btn.active {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
}
.reg-table {
  display: flex;
  flex-direction: column;
  gap: 4px;
  max-height: 440px;
  overflow-y: auto;
}
.reg-table.compact {
  max-height: 220px;
}
.reg-row {
  display: grid;
  grid-template-columns: 58px 1fr auto auto;
  align-items: center;
  gap: 6px;
  padding: 5px 7px;
  border-radius: 5px;
  background: var(--bg);
  font-size: 12px;
}
.reg-addr {
  font-weight: 700;
  color: var(--accent);
}
.reg-label {
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.reg-val {
  font-weight: 600;
}
@media (max-width: 960px) {
  .mod-layout {
    grid-template-columns: 1fr;
    grid-template-rows: 46vh 1fr;
  }
  .ctrl-col {
    border-left: none;
    border-top: 1px solid var(--border);
  }
}
</style>
