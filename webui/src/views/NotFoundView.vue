<script setup lang="ts">
import { RouterLink } from "vue-router";
</script>

<template>
  <div class="page">
    <div class="panel">
      <h2>页面不存在</h2>
      <p class="meta">该路由未交付或地址有误。</p>
      <RouterLink to="/overview" class="btn btn-primary">回到总览</RouterLink>
    </div>
  </div>
</template>
